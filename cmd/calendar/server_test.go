package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
	"github.com/mark3labs/mcp-go/mcp"
)

// The fake account follows go-webdav's server layout, which tells resources
// apart by path depth: principal, calendar home set, calendars, objects.
const (
	principalPath = "/alice/"
	homeSetPath   = "/alice/calendars/"
	personalPath  = "/alice/calendars/personal/"
	workPath      = "/alice/calendars/work/"
	tasksPath     = "/alice/calendars/tasks/"
	holidaysPath  = "/alice/calendars/holidays/"
)

var madrid = mustLoad("Europe/Madrid")

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// memBackend is an in-memory CalDAV account. Its calendar-query returns every
// object of the calendar, like a server that ignores the time range: the
// tools must then filter and expand on their own. With applyRange it keeps
// what meets the range, reading dates as UTC days.
type memBackend struct {
	mu      sync.Mutex
	objects map[string]*caldav.CalendarObject
	etag    int
	queries []caldav.CalendarQuery

	applyRange bool
	// afterGet runs after an object is read, to simulate a change made by
	// another client in between.
	afterGet func(path string)
}

func newMemBackend() *memBackend {
	return &memBackend{objects: map[string]*caldav.CalendarObject{}}
}

var testCalendars = []caldav.Calendar{
	{Path: personalPath, Name: "Personal", SupportedComponentSet: []string{"VEVENT"}},
	{Path: workPath, Name: "Work"},
	{Path: tasksPath, Name: "Tasks", SupportedComponentSet: []string{"VTODO"}},
	{Path: holidaysPath, Name: "Holidays", SupportedComponentSet: []string{"VEVENT"}, ReadOnly: true},
}

func (b *memBackend) CurrentUserPrincipal(context.Context) (string, error) { return principalPath, nil }
func (b *memBackend) CalendarHomeSetPath(context.Context) (string, error)  { return homeSetPath, nil }
func (b *memBackend) CreateCalendar(context.Context, *caldav.Calendar) error {
	return webdav.NewHTTPError(http.StatusForbidden, nil)
}
func (b *memBackend) ListCalendars(context.Context) ([]caldav.Calendar, error) {
	return testCalendars, nil
}

func (b *memBackend) GetCalendar(_ context.Context, p string) (*caldav.Calendar, error) {
	for _, c := range testCalendars {
		if c.Path == p {
			return &c, nil
		}
	}
	return nil, webdav.NewHTTPError(http.StatusNotFound, nil)
}

func (b *memBackend) GetCalendarObject(_ context.Context, p string, _ *caldav.CalendarCompRequest) (*caldav.CalendarObject, error) {
	b.mu.Lock()
	obj, ok := b.objects[p]
	b.mu.Unlock()
	if !ok {
		return nil, webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	if b.afterGet != nil {
		defer b.afterGet(p)
	}
	return obj, nil
}

func (b *memBackend) ListCalendarObjects(_ context.Context, p string, _ *caldav.CalendarCompRequest) ([]caldav.CalendarObject, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []caldav.CalendarObject
	for k, o := range b.objects {
		if strings.HasPrefix(k, p) {
			out = append(out, *o)
		}
	}
	return out, nil
}

func (b *memBackend) QueryCalendarObjects(ctx context.Context, p string, q *caldav.CalendarQuery) ([]caldav.CalendarObject, error) {
	b.mu.Lock()
	b.queries = append(b.queries, *q)
	b.mu.Unlock()
	objs, err := b.ListCalendarObjects(ctx, p, nil)
	if err != nil || !b.applyRange {
		return objs, err
	}
	return caldav.Filter(q, objs)
}

func (b *memBackend) PutCalendarObject(_ context.Context, p string, cal *ical.Calendar, opts *caldav.PutCalendarObjectOptions) (*caldav.CalendarObject, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	old, exists := b.objects[p]
	if opts.IfNoneMatch.IsWildcard() && exists {
		return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, nil)
	}
	if opts.IfMatch.IsSet() {
		if !exists {
			return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, nil)
		}
		if ok, _ := opts.IfMatch.MatchETag(old.ETag); !ok {
			return nil, webdav.NewHTTPError(http.StatusPreconditionFailed, nil)
		}
	}
	b.etag++
	obj := &caldav.CalendarObject{Path: p, ModTime: time.Now(), ETag: fmt.Sprintf("etag-%d", b.etag), Data: cal}
	b.objects[p] = obj
	return obj, nil
}

func (b *memBackend) DeleteCalendarObject(_ context.Context, p string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.objects[p]; !ok {
		return webdav.NewHTTPError(http.StatusNotFound, nil)
	}
	delete(b.objects, p)
	return nil
}

// seed stores an iCalendar text as the object at p.
func (b *memBackend) seed(t *testing.T, p string, lines ...string) {
	t.Helper()
	cal, err := ical.NewDecoder(strings.NewReader(strings.Join(lines, "\r\n") + "\r\n")).Decode()
	if err != nil {
		t.Fatalf("seed %s: %v", p, err)
	}
	if _, err := b.PutCalendarObject(context.Background(), p, cal, &caldav.PutCalendarObjectOptions{}); err != nil {
		t.Fatal(err)
	}
}

func (b *memBackend) object(p string) *caldav.CalendarObject {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.objects[p]
}

// testNow is the current time every test runs at: Monday 30 November 2026,
// 08:00 in Madrid.
var testNow = time.Date(2026, 11, 30, 8, 0, 0, 0, madrid)

// startServer serves a fresh account and points svc at it.
func startServer(t *testing.T) *memBackend {
	t.Helper()
	b := newMemBackend()
	srv := httptest.NewServer(&caldav.Handler{Backend: b})
	t.Cleanup(srv.Close)
	s, err := newService(serviceConfig{URL: srv.URL + "/", Location: madrid})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return testNow }
	prev := svc
	svc = s
	t.Cleanup(func() { svc = prev })
	return b
}

type handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)

// call runs a tool and returns its text and whether it is an error result.
func call(t *testing.T, h handler, args map[string]any) (string, bool) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	res, err := h(context.Background(), req)
	if err != nil {
		t.Fatalf("handler returned a Go error: %v", err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// mustCall runs a tool that must succeed and decodes its JSON into T.
func mustCall[T any](t *testing.T, h handler, args map[string]any) T {
	t.Helper()
	text, isErr := call(t, h, args)
	if isErr {
		t.Fatalf("%v: %s", args, text)
	}
	var out T
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return out
}

type eventList struct {
	TimeZone  string      `json:"time_zone"`
	Count     int         `json:"count"`
	Truncated bool        `json:"truncated"`
	Events    []eventView `json:"events"`
	Notes     []string    `json:"notes"`
}

type eventResult struct {
	Event eventView `json:"event"`
}

func TestListCalendars(t *testing.T) {
	startServer(t)
	got := mustCall[struct {
		TimeZone  string         `json:"time_zone"`
		Calendars []calendarView `json:"calendars"`
	}](t, handleListCalendars, nil)
	if got.TimeZone != "Europe/Madrid" {
		t.Errorf("time_zone = %q", got.TimeZone)
	}
	names := map[string]calendarView{}
	for _, c := range got.Calendars {
		names[c.Name] = c
	}
	if len(got.Calendars) != 3 || names["Tasks"].Path != "" {
		t.Fatalf("calendars = %+v, want the three that hold events", got.Calendars)
	}
	if !names["Personal"].Default || !names["Holidays"].ReadOnly {
		t.Errorf("default/read-only wrong: %+v", got.Calendars)
	}
}

func TestEventLifecycle(t *testing.T) {
	b := startServer(t)
	created := mustCall[eventResult](t, handleCreateEvent, map[string]any{
		"summary": "Dentist", "start": "2026-12-02T10:00", "duration_minutes": 45.0,
		"location": "Calle Mayor 1", "calendar": "work",
	})
	ev := created.Event
	if !strings.HasPrefix(ev.ID, workPath) || ev.Start != "2026-12-02T10:00:00+01:00" || ev.End != "2026-12-02T10:45:00+01:00" {
		t.Fatalf("created %+v", ev)
	}
	stored := b.object(ev.ID).Data.Children[0]
	if v := stored.Props.Get(ical.PropDateTimeStart).Value; v != "20261202T090000Z" {
		t.Errorf("DTSTART stored as %q, want UTC", v)
	}

	list := mustCall[eventList](t, handleListEvents, map[string]any{"start": "2026-12-01", "end": "2026-12-07"})
	if list.Count != 1 || list.Events[0].ID != ev.ID || list.Events[0].Location != "Calle Mayor 1" {
		t.Fatalf("list = %+v", list)
	}

	// A new start alone keeps the length; an empty location removes it.
	updated := mustCall[eventResult](t, handleUpdateEvent, map[string]any{
		"id": ev.ID, "start": "2026-12-03T16:30:00+01:00", "summary": "Dentist (moved)", "location": "",
	})
	if updated.Event.Start != "2026-12-03T16:30:00+01:00" || updated.Event.End != "2026-12-03T17:15:00+01:00" ||
		updated.Event.Summary != "Dentist (moved)" || updated.Event.Location != "" {
		t.Fatalf("updated %+v", updated.Event)
	}
	if seq := b.object(ev.ID).Data.Children[0].Props.Get(ical.PropSequence); seq == nil || seq.Value != "1" {
		t.Errorf("SEQUENCE not bumped: %+v", seq)
	}

	deleted := mustCall[map[string]any](t, handleDeleteEvent, map[string]any{"id": ev.ID})
	if deleted["deleted"] != true || deleted["verified"] != true || deleted["summary"] != "Dentist (moved)" {
		t.Fatalf("delete = %+v", deleted)
	}
	if b.object(ev.ID) != nil {
		t.Fatal("the event is still stored")
	}
	if text, isErr := call(t, handleDeleteEvent, map[string]any{"id": ev.ID}); !isErr || !strings.Contains(text, "no event with id") {
		t.Errorf("deleting again: %s", text)
	}
}

func TestAllDayEvents(t *testing.T) {
	b := startServer(t)
	ev := mustCall[eventResult](t, handleCreateEvent, map[string]any{
		"summary": "Holidays", "start": "2026-12-24", "end": "2026-12-26",
	}).Event
	if !ev.AllDay || ev.Start != "2026-12-24" || ev.End != "2026-12-26" {
		t.Fatalf("created %+v", ev)
	}
	stored := b.object(ev.ID).Data.Children[0]
	if s, e := stored.Props.Get(ical.PropDateTimeStart), stored.Props.Get(ical.PropDateTimeEnd); s.Value != "20261224" || e.Value != "20261227" || s.ValueType() != ical.ValueDate {
		t.Errorf("stored DTSTART %+v DTEND %+v; want dates with an exclusive end", s, e)
	}
	// A one-day range that only touches the last day still finds it.
	list := mustCall[eventList](t, handleListEvents, map[string]any{"start": "2026-12-26", "end": "2026-12-26"})
	if list.Count != 1 {
		t.Fatalf("list on the last day = %+v", list)
	}
	// Moving the start keeps the three days.
	moved := mustCall[eventResult](t, handleUpdateEvent, map[string]any{"id": ev.ID, "start": "2026-12-28"}).Event
	if moved.Start != "2026-12-28" || moved.End != "2026-12-30" {
		t.Errorf("moved %+v", moved)
	}
	for _, bad := range []map[string]any{
		{"summary": "x", "start": "2026-12-24", "end": "2026-12-25T10:00"},
		{"summary": "x", "start": "2026-12-24", "duration_minutes": 30.0},
		{"summary": "x", "start": "2026-12-24T10:00", "end": "2026-12-24T09:00"},
		{"summary": "  ", "start": "2026-12-24"},
		{"summary": "x", "start": "tomorrow"},
	} {
		if text, isErr := call(t, handleCreateEvent, bad); !isErr {
			t.Errorf("%v accepted: %s", bad, text)
		}
	}
}

func TestRecurringEventsAreExpanded(t *testing.T) {
	b := startServer(t)
	b.seed(t, personalPath+"standup.ics",
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
		"BEGIN:VEVENT", "UID:standup@test", "DTSTAMP:20261001T000000Z",
		// Starts in summer time; the series stays at 10:00 local after the
		// change on 25 October.
		"DTSTART;TZID=Europe/Madrid:20261019T100000", "DTEND;TZID=Europe/Madrid:20261019T101500",
		"RRULE:FREQ=WEEKLY;COUNT=8", "SUMMARY:Standup",
		// Two exceptions in one comma-separated EXDATE.
		"EXDATE;TZID=Europe/Madrid:20261102T100000,20261109T100000",
		"END:VEVENT",
		"BEGIN:VEVENT", "UID:standup@test", "DTSTAMP:20261001T000000Z",
		"RECURRENCE-ID;TZID=Europe/Madrid:20261116T100000",
		"DTSTART;TZID=Europe/Madrid:20261116T150000", "DTEND;TZID=Europe/Madrid:20261116T153000",
		"SUMMARY:Standup (moved)",
		"END:VEVENT",
		"END:VCALENDAR")

	list := mustCall[eventList](t, handleListEvents, map[string]any{"start": "2026-10-01", "end": "2026-12-31"})
	var got []string
	for _, e := range list.Events {
		got = append(got, e.Start+" "+e.Summary)
		if e.ID != personalPath+"standup.ics" || !e.Recurring || e.RecurrenceID == "" {
			t.Errorf("occurrence %+v", e)
		}
	}
	want := []string{
		"2026-10-19T10:00:00+02:00 Standup",
		"2026-10-26T10:00:00+01:00 Standup",
		"2026-11-16T15:00:00+01:00 Standup (moved)",
		"2026-11-23T10:00:00+01:00 Standup",
		"2026-11-30T10:00:00+01:00 Standup",
		"2026-12-07T10:00:00+01:00 Standup",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("occurrences:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The query asked the server for VEVENTs in the range, a day wider.
	if len(b.queries) == 0 || len(b.queries[0].CompFilter.Comps) != 1 || b.queries[0].CompFilter.Comps[0].Name != "VEVENT" ||
		!b.queries[0].CompFilter.Comps[0].Start.Equal(time.Date(2026, 9, 30, 0, 0, 0, 0, madrid)) {
		t.Errorf("query sent: %+v", b.queries)
	}
}

func TestDenseRecurrenceIsCapped(t *testing.T) {
	b := startServer(t)
	b.seed(t, personalPath+"tick.ics",
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
		"BEGIN:VEVENT", "UID:tick@test", "DTSTAMP:20261001T000000Z",
		"DTSTART:20200101T000000Z", "DURATION:PT1M", "RRULE:FREQ=MINUTELY", "SUMMARY:Tick",
		"END:VEVENT", "END:VCALENDAR")
	start := time.Now()
	list := mustCall[eventList](t, handleListEvents, map[string]any{"start": "2026-12-01", "end": "2026-12-02"})
	if time.Since(start) > 20*time.Second {
		t.Errorf("expansion took %s", time.Since(start))
	}
	if len(list.Notes) == 0 || !strings.Contains(list.Notes[0], "recurs too often") {
		t.Fatalf("notes = %v", list.Notes)
	}
}

func TestTZIDForms(t *testing.T) {
	b := startServer(t)
	// 09:00 in each event's zone, shown in Madrid.
	want := map[string]string{
		"iana":    "2026-12-01T15:00:00+01:00", // America/Bogota, UTC-5
		"mozilla": "2026-12-01T15:00:00+01:00", // the same zone with a client prefix
		"windows": "2026-12-01T15:00:00+01:00", // Eastern Standard Time, UTC-5 in December
		"unknown": "2026-12-01T09:00:00+01:00", // unresolvable: read in the server's zone
		"utc":     "2026-12-01T10:00:00+01:00",
		"float":   "2026-12-01T09:00:00+01:00", // no zone at all: the server's
	}
	starts := map[string]string{
		"iana":    "DTSTART;TZID=America/Bogota:20261201T090000",
		"mozilla": "DTSTART;TZID=/mozilla.org/20050126_1/America/Bogota:20261201T090000",
		"windows": "DTSTART;TZID=Eastern Standard Time:20261201T090000",
		"unknown": "DTSTART;TZID=Somewhere Standard Time:20261201T090000",
		"utc":     "DTSTART:20261201T090000Z",
		"float":   "DTSTART:20261201T090000",
	}
	for name, start := range starts {
		b.seed(t, personalPath+name+".ics",
			"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
			"BEGIN:VEVENT", "UID:"+name+"@test", "DTSTAMP:20261001T000000Z",
			start, "DURATION:PT1H", "SUMMARY:"+name, "END:VEVENT", "END:VCALENDAR")
	}
	list := mustCall[eventList](t, handleListEvents, map[string]any{"start": "2026-12-01", "end": "2026-12-01"})
	if list.Count != len(want) {
		t.Fatalf("list = %+v", list)
	}
	for _, e := range list.Events {
		if e.Start != want[e.Summary] {
			t.Errorf("%s: start %s, want %s", e.Summary, e.Start, want[e.Summary])
		}
	}
}

func TestCheckAvailability(t *testing.T) {
	b := startServer(t)
	event := func(file, summary, start, end string, extra ...string) {
		lines := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
			"BEGIN:VEVENT", "UID:" + file + "@test", "DTSTAMP:20261001T000000Z",
			"DTSTART" + start, "DTEND" + end, "SUMMARY:" + summary}
		lines = append(lines, extra...)
		lines = append(lines, "END:VEVENT", "END:VCALENDAR")
		b.seed(t, personalPath+file+".ics", lines...)
	}
	tz := ";TZID=Europe/Madrid:20261201T"
	event("a", "A", tz+"090000", tz+"100000")
	event("b", "B", tz+"093000", tz+"110000")
	event("lunch", "Lunch", tz+"120000", tz+"130000", "TRANSP:TRANSPARENT")
	event("cancelled", "Cancelled", tz+"140000", tz+"150000", "STATUS:CANCELLED")
	event("holiday", "Holiday", ";VALUE=DATE:20261201", ";VALUE=DATE:20261202")
	event("c", "C", tz+"160000", tz+"170000")

	got := mustCall[struct {
		Busy []struct {
			Start, End string
			Events     []string
		} `json:"busy"`
		Free        []freeSlot `json:"free"`
		FreeMinutes int        `json:"free_minutes"`
	}](t, handleCheckAvailability, map[string]any{
		"start": "2026-12-01", "end": "2026-12-01", "day_start": "08:00", "day_end": "18:00",
	})
	if len(got.Busy) != 2 || got.Busy[0].Start != "2026-12-01T09:00:00+01:00" || got.Busy[0].End != "2026-12-01T11:00:00+01:00" ||
		strings.Join(got.Busy[0].Events, ",") != "A,B" || strings.Join(got.Busy[1].Events, ",") != "C" {
		t.Fatalf("busy = %+v", got.Busy)
	}
	var free []string
	for _, f := range got.Free {
		free = append(free, fmt.Sprintf("%s-%s/%d", f.Start[11:16], f.End[11:16], f.Minutes))
	}
	if strings.Join(free, " ") != "08:00-09:00/60 11:00-16:00/300 17:00-18:00/60" || got.FreeMinutes != 420 {
		t.Fatalf("free = %v (%d minutes)", free, got.FreeMinutes)
	}

	// Slots shorter than min_free_minutes are left out.
	got2 := mustCall[struct {
		Free []freeSlot `json:"free"`
	}](t, handleCheckAvailability, map[string]any{
		"start": "2026-12-01", "end": "2026-12-01", "day_start": "08:00", "day_end": "18:00", "min_free_minutes": 90.0,
	})
	if len(got2.Free) != 1 || got2.Free[0].Minutes != 300 {
		t.Fatalf("free with min 90 = %+v", got2.Free)
	}
}

// The day window follows the wall clock, also on a daylight-saving day.
func TestFreeSlotsDayWindowOnDSTChange(t *testing.T) {
	from := time.Date(2026, 3, 29, 0, 0, 0, 0, madrid) // clocks go forward at 02:00
	to := from.AddDate(0, 0, 1)
	free := freeSlots(nil, from, to, dayWindow{from: 9 * 60, to: 18 * 60}, time.Minute, madrid)
	if len(free) != 1 || free[0].Start != "2026-03-29T09:00:00+02:00" || free[0].End != "2026-03-29T18:00:00+02:00" {
		t.Fatalf("free = %+v", free)
	}
}

func TestUpdateConflict(t *testing.T) {
	b := startServer(t)
	ev := mustCall[eventResult](t, handleCreateEvent, map[string]any{"summary": "Call", "start": "2026-12-02T10:00"}).Event
	// Another client changes the event right after the tool reads it.
	b.afterGet = func(p string) {
		b.mu.Lock()
		changed := *b.objects[p]
		changed.ETag = "changed-elsewhere"
		b.objects[p] = &changed
		b.mu.Unlock()
	}
	text, isErr := call(t, handleUpdateEvent, map[string]any{"id": ev.ID, "summary": "Call (moved)"})
	if !isErr || !strings.Contains(text, "changed on the server") {
		t.Fatalf("got %q (error %v), want a conflict", text, isErr)
	}
	if s, _ := b.object(ev.ID).Data.Children[0].Props.Text(ical.PropSummary); s != "Call" {
		t.Errorf("the other client's version was overwritten: %q", s)
	}
}

func TestReadOnlyCalendar(t *testing.T) {
	b := startServer(t)
	if text, isErr := call(t, handleCreateEvent, map[string]any{"summary": "x", "start": "2026-12-02", "calendar": "Holidays"}); !isErr || !strings.Contains(text, "read-only") {
		t.Errorf("create in a read-only calendar: %s", text)
	}
	b.seed(t, holidaysPath+"xmas.ics",
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
		"BEGIN:VEVENT", "UID:xmas@test", "DTSTAMP:20261001T000000Z",
		"DTSTART;VALUE=DATE:20261225", "SUMMARY:Christmas", "END:VEVENT", "END:VCALENDAR")
	for _, h := range []handler{handleUpdateEvent, handleDeleteEvent} {
		if text, isErr := call(t, h, map[string]any{"id": holidaysPath + "xmas.ics", "summary": "x"}); !isErr || !strings.Contains(text, "read-only") {
			t.Errorf("change in a read-only calendar: %s", text)
		}
	}
}

// Ids are sent to the server as paths, so only a clean path inside one of the
// account's calendars is accepted.
func TestEventIDsAreConfined(t *testing.T) {
	b := startServer(t)
	b.seed(t, personalPath+"ok.ics",
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
		"BEGIN:VEVENT", "UID:ok@test", "DTSTAMP:20261001T000000Z",
		"DTSTART:20261201T100000Z", "SUMMARY:ok", "END:VEVENT", "END:VCALENDAR")
	for _, id := range []string{
		"ok.ics",
		personalPath + "../work/ok.ics",
		personalPath,
		"/alice/other/ok.ics",
		personalPath + "sub/ok.ics",
		personalPath + "ok.ics?x=1",
		"http://evil.example" + personalPath + "ok.ics",
	} {
		if text, isErr := call(t, handleDeleteEvent, map[string]any{"id": id}); !isErr {
			t.Errorf("id %q accepted: %s", id, text)
		}
	}
	if b.object(personalPath+"ok.ics") == nil {
		t.Fatal("an event was deleted through a bad id")
	}
}

func TestListEventsArguments(t *testing.T) {
	b := startServer(t)
	for i, s := range []string{"Gym", "Team meeting", "Gym"} {
		b.seed(t, fmt.Sprintf("%se%d.ics", personalPath, i),
			"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
			"BEGIN:VEVENT", fmt.Sprintf("UID:e%d@test", i), "DTSTAMP:20261001T000000Z",
			fmt.Sprintf("DTSTART:202612%02dT100000Z", i+1), "DURATION:PT1H", "SUMMARY:"+s, "END:VEVENT", "END:VCALENDAR")
	}
	if got := mustCall[eventList](t, handleListEvents, map[string]any{"query": "gym"}); got.Count != 2 {
		t.Errorf("query gym: %+v", got)
	}
	if got := mustCall[eventList](t, handleListEvents, map[string]any{"max_results": 1.0}); got.Count != 1 || !got.Truncated {
		t.Errorf("max_results 1: %+v", got)
	}
	// The default range starts at the current time (30 Nov 08:00) and lasts a week.
	if got := mustCall[eventList](t, handleListEvents, nil); got.Count != 3 {
		t.Errorf("default range: %+v", got)
	}
	if got := mustCall[eventList](t, handleListEvents, map[string]any{"calendar": "Work"}); got.Count != 0 {
		t.Errorf("calendar Work: %+v", got)
	}
	for _, bad := range []map[string]any{
		{"calendar": "nope"},
		{"start": "2026-12-05", "end": "2026-12-01"},
		{"start": "2026-01-01", "end": "2027-06-01"},
		{"start": "yesterday"},
	} {
		if text, isErr := call(t, handleListEvents, bad); !isErr {
			t.Errorf("%v accepted: %s", bad, text)
		}
	}
}

func TestNewServiceChecksConfiguration(t *testing.T) {
	for _, c := range []serviceConfig{
		{URL: ""},
		{URL: "ftp://example.com/"},
		{URL: "https://user:pass@example.com/dav/"},
		{URL: "https://example.com/dav/?x=1"},
		{URL: "https://example.com/dav/", Username: "alice"},
		{URL: "http://caldav.example.com/dav/", Username: "alice", Password: "secret"},
	} {
		if _, err := newService(c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	for _, c := range []serviceConfig{
		{URL: "https://example.com/dav/", Username: "alice", Password: "secret"},
		{URL: "http://127.0.0.1:5232/", Username: "alice", Password: "secret"},
		{URL: "http://192.168.1.20:5232/"},
		{URL: "http://100.92.68.30:5232/"}, // a Tailscale address
	} {
		if _, err := newService(c); err != nil {
			t.Errorf("refused %+v: %v", c, err)
		}
	}
}

// A redirect to another host is not followed: it would carry the account's
// password there.
func TestRedirectToAnotherHostRefused(t *testing.T) {
	var reached bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1)+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	s, err := newService(serviceConfig{URL: first.URL + "/", Username: "alice", Password: "secret", Location: madrid})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.calendars(context.Background(), true); err == nil {
		t.Fatal("discovery succeeded through a cross-host redirect")
	}
	if reached {
		t.Fatal("the other host was contacted")
	}
}

func TestBasicAuthIsSent(t *testing.T) {
	b := newMemBackend()
	h := &caldav.Handler{Backend: b}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "alice" || p != "secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	good, _ := newService(serviceConfig{URL: srv.URL + "/", Username: "alice", Password: "secret", Location: madrid})
	if _, err := good.calendars(context.Background(), true); err != nil {
		t.Fatalf("with the right password: %v", err)
	}
	bad, _ := newService(serviceConfig{URL: srv.URL + "/", Username: "alice", Password: "wrong", Location: madrid})
	if _, err := bad.calendars(context.Background(), true); err == nil {
		t.Fatal("discovery succeeded with a wrong password")
	}
}

// A body of exactly the cap is read to the end; one byte more fails.
func TestCappedBody(t *testing.T) {
	const max = 8
	read := func(n int) error {
		body := &cappedBody{ReadCloser: io.NopCloser(strings.NewReader(strings.Repeat("x", n))), remaining: max + 1}
		_, err := io.ReadAll(body)
		return err
	}
	if err := read(max); err != nil {
		t.Errorf("a body of exactly the cap: %v", err)
	}
	if err := read(max + 1); err != errResponseTooLarge {
		t.Errorf("a body over the cap: got %v, want errResponseTooLarge", err)
	}
}

// The URL of one calendar, as calendar apps show it, works as
// DROIDMCP_CALDAV_URL too.
func TestCalendarURLAsEndpoint(t *testing.T) {
	b := newMemBackend()
	srv := httptest.NewServer(&caldav.Handler{Backend: b})
	defer srv.Close()
	s, err := newService(serviceConfig{URL: srv.URL + workPath, Location: madrid})
	if err != nil {
		t.Fatal(err)
	}
	cals, err := s.calendars(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pickCalendar(cals, "Work"); err != nil {
		t.Fatalf("calendars found from a calendar URL: %v (%s)", err, describeCalendars(cals))
	}
}

func TestParseWhen(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-01T10:00:00+01:00": "2026-12-01T10:00:00+01:00",
		"2026-12-01T09:00:00Z":      "2026-12-01T10:00:00+01:00",
		"2026-12-01T10:00":          "2026-12-01T10:00:00+01:00",
		"2026-12-01 10:00:30":       "2026-12-01T10:00:30+01:00",
		"2026-07-01T10:00":          "2026-07-01T10:00:00+02:00",
	} {
		w, err := parseWhen(in, madrid)
		if err != nil || w.date || formatTime(w.t, madrid) != want {
			t.Errorf("%s: %v %v %v, want %s", in, formatTime(w.t, madrid), w.date, err, want)
		}
	}
	if w, err := parseWhen("2026-12-01", madrid); err != nil || !w.date || !w.t.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, madrid)) {
		t.Errorf("date: %+v %v", w, err)
	}
}
