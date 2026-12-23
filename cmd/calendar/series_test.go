package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"
)

const seriesPath = personalPath + "series.ics"

// seedSeries stores a series with the given properties and, after it, the
// changed instances in overrides (each the lines of one VEVENT).
func (b *memBackend) seedSeries(t *testing.T, props []string, overrides ...[]string) {
	t.Helper()
	lines := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN"}
	for _, ev := range append([][]string{props}, overrides...) {
		lines = append(lines, "BEGIN:VEVENT", "UID:series@test", "DTSTAMP:20260101T000000Z")
		lines = append(append(lines, ev...), "END:VEVENT")
	}
	b.seed(t, seriesPath, append(lines, "END:VCALENDAR")...)
}

// listed returns the occurrences in a range as "start/end summary".
func listed(t *testing.T, start, end string) []string {
	t.Helper()
	var out []string
	for _, e := range mustCall[eventList](t, handleListEvents, map[string]any{"start": start, "end": end}).Events {
		out = append(out, strings.TrimSpace(e.Start+"/"+e.End+" "+e.Summary))
	}
	return out
}

func wantListed(t *testing.T, start, end string, want ...string) {
	t.Helper()
	if got := listed(t, start, end); !slices.Equal(got, want) {
		t.Errorf("occurrences:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Every occurrence has the series' id, so a new time given for a later one
// must keep the series' first day, and with it the occurrences before.
func TestRetimeSeriesFromALaterOccurrence(t *testing.T) {
	weekly := []string{"DTSTART;TZID=Europe/Madrid:20260105T100000", "DTEND;TZID=Europe/Madrid:20260105T110000", "RRULE:FREQ=WEEKLY"}
	for name, tc := range map[string]struct {
		change map[string]any
		want   string
	}{
		"start":                {map[string]any{"start": "2026-12-28T11:00"}, "T11:00:00+01:00/T12:00:00+01:00"},
		"start with an offset": {map[string]any{"start": "2026-12-28T05:00:00-05:00"}, "T11:00:00+01:00/T12:00:00+01:00"},
		"start and end":        {map[string]any{"start": "2026-12-28T11:00", "end": "2026-12-28T11:30"}, "T11:00:00+01:00/T11:30:00+01:00"},
		"start and duration":   {map[string]any{"start": "2026-12-28T11:00", "duration_minutes": 90.0}, "T11:00:00+01:00/T12:30:00+01:00"},
		"end":                  {map[string]any{"end": "2026-12-28T12:15"}, "T10:00:00+01:00/T12:15:00+01:00"},
		"duration":             {map[string]any{"duration_minutes": 20.0}, "T10:00:00+01:00/T10:20:00+01:00"},
	} {
		t.Run(name, func(t *testing.T) {
			b := startServer(t)
			b.seedSeries(t, weekly)
			tc.change["id"] = seriesPath
			ev := mustCall[eventResult](t, handleUpdateEvent, tc.change).Event
			from, to, _ := strings.Cut(tc.want, "/")
			if ev.Start != "2026-01-05"+from || ev.End != "2026-01-05"+to || !ev.Recurring {
				t.Errorf("updated %+v", ev)
			}
			for _, day := range []string{"2026-01-05", "2026-12-21", "2026-12-28"} {
				wantListed(t, day, day, day+from+"/"+day+to)
			}
			// The series keeps following Madrid's clock.
			if v := b.object(seriesPath).Data.Children[0].Props.Get(ical.PropDateTimeStart); v.Params.Get(ical.PropTimezoneID) != "Europe/Madrid" {
				t.Errorf("DTSTART = %+v", v)
			}
		})
	}
}

func TestRetimeSeriesRejects(t *testing.T) {
	b := startServer(t)
	timed := []string{"DTSTART;TZID=Europe/Madrid:20260105T100000", "DTEND;TZID=Europe/Madrid:20260105T110000"}
	for name, tc := range map[string]struct {
		props  []string
		change map[string]any
		want   string
	}{
		"a day without occurrence": {append(timed[:2:2], "RRULE:FREQ=WEEKLY"), map[string]any{"start": "2026-12-29T11:00"}, "no occurrence on 2026-12-29"},
		"an excluded day": {append(timed[:2:2], "RRULE:FREQ=WEEKLY", "EXDATE;TZID=Europe/Madrid:20260112T100000"),
			map[string]any{"start": "2026-01-12T11:00"}, "no occurrence on 2026-01-12"},
		"an end on another day": {append(timed[:2:2], "RRULE:FREQ=WEEKLY"), map[string]any{"end": "2026-12-30T11:00"}, "give start too"},
		"an end before start":   {append(timed[:2:2], "RRULE:FREQ=WEEKLY"), map[string]any{"start": "2026-12-28T11:00", "end": "2026-12-28T10:30"}, "end must be after start"},
		"a date for a time":     {append(timed[:2:2], "RRULE:FREQ=WEEKLY"), map[string]any{"start": "2026-12-28"}, "timed series"},
		"a time for a date":     {[]string{"DTSTART;VALUE=DATE:20260105", "RRULE:FREQ=WEEKLY"}, map[string]any{"start": "2026-12-28T10:00"}, "all-day series"},
		"another day in the series' zone": {[]string{"DTSTART;TZID=America/Bogota:20260105T230000", "DURATION:PT1H", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			map[string]any{"start": "2026-01-06T07:00"}, "another day in the time zone of the series"},
		"a rule with hours": {append(timed[:2:2], "RRULE:FREQ=DAILY;BYHOUR=10,16"), map[string]any{"start": "2026-01-06T11:00"}, "sets its hours"},
		"hourly":            {append(timed[:2:2], "RRULE:FREQ=HOURLY;INTERVAL=30"), map[string]any{"start": "2026-01-05T11:00"}, "sets its hours"},
		"an unknown rule":   {append(timed[:2:2], "RRULE:FREQ=SOMETIMES"), map[string]any{"start": "2026-01-05T11:00"}, "not understood"},
	} {
		t.Run(name, func(t *testing.T) {
			b.seedSeries(t, tc.props)
			etag := b.object(seriesPath).ETag
			tc.change["id"] = seriesPath
			if text, isErr := call(t, handleUpdateEvent, tc.change); !isErr || !strings.Contains(text, tc.want) {
				t.Errorf("got %q (error %v), want an error with %q", text, isErr, tc.want)
			}
			if b.object(seriesPath).ETag != etag {
				t.Error("the series was written")
			}
		})
	}
}

// Deleted and changed occurrences are named by their start, so they follow
// the series to its new time.
func TestRetimeSeriesMovesItsExceptions(t *testing.T) {
	for name, form := range map[string]struct{ start, end, except, until string }{
		"zoned": {";TZID=Europe/Madrid:20261019T100000", ";TZID=Europe/Madrid:20261019T110000", ";TZID=Europe/Madrid:20261102T100000,20261109T100000", "20261214T090000Z"},
		// Other clients write the same series with the exceptions in UTC and
		// the end of the last day as UNTIL.
		"exceptions in UTC": {";TZID=Europe/Madrid:20261019T100000", ";TZID=Europe/Madrid:20261019T110000", ":20261102T090000Z,20261109T090000Z", "20261214T225959Z"},
		"floating":          {":20261019T100000", ":20261019T110000", ":20261102T100000,20261109T100000", "20261214T100000"},
		"date until":        {";TZID=Europe/Madrid:20261019T100000", ";TZID=Europe/Madrid:20261019T110000", ";TZID=Europe/Madrid:20261102T100000,20261109T100000", "20261214"},
	} {
		t.Run(name, func(t *testing.T) {
			b := startServer(t)
			b.seedSeries(t,
				[]string{"DTSTART" + form.start, "DTEND" + form.end, "SUMMARY:S", "RRULE:FREQ=WEEKLY;UNTIL=" + form.until + ";BYDAY=MO", "EXDATE" + form.except},
				// One instance with only its name changed, one moved to the
				// afternoon and one that lasts longer than the series.
				[]string{"RECURRENCE-ID;TZID=Europe/Madrid:20261116T100000", "DTSTART;TZID=Europe/Madrid:20261116T100000", "DTEND;TZID=Europe/Madrid:20261116T110000", "SUMMARY:Renamed"},
				[]string{"RECURRENCE-ID:20261123T090000Z", "DTSTART;TZID=Europe/Madrid:20261123T160000", "DTEND;TZID=Europe/Madrid:20261123T170000", "SUMMARY:Moved"},
				[]string{"RECURRENCE-ID;TZID=Europe/Madrid:20261130T100000", "DTSTART;TZID=Europe/London:20261130T090000", "DURATION:PT3H", "SUMMARY:Long"},
			)
			wantListed(t, "2026-10-01", "2026-12-31",
				"2026-10-19T10:00:00+02:00/2026-10-19T11:00:00+02:00 S",
				"2026-10-26T10:00:00+01:00/2026-10-26T11:00:00+01:00 S",
				"2026-11-16T10:00:00+01:00/2026-11-16T11:00:00+01:00 Renamed",
				"2026-11-23T16:00:00+01:00/2026-11-23T17:00:00+01:00 Moved",
				"2026-11-30T10:00:00+01:00/2026-11-30T13:00:00+01:00 Long",
				"2026-12-07T10:00:00+01:00/2026-12-07T11:00:00+01:00 S",
				"2026-12-14T10:00:00+01:00/2026-12-14T11:00:00+01:00 S")
			// Moved to noon, and from there to a time before the original 10:00.
			for _, c := range []struct{ start, clock, end, long string }{
				{"2026-12-07T12:00", "12:00:00", "12:30:00", "15:00:00"},
				{"2026-12-07T08:15", "08:15:00", "08:45:00", "11:15:00"},
			} {
				mustCall[eventResult](t, handleUpdateEvent, map[string]any{"id": seriesPath, "start": c.start, "duration_minutes": 30.0})
				at := func(day, zone, end string) string {
					return day + "T" + c.clock + zone + "/" + day + "T" + end + zone
				}
				wantListed(t, "2026-10-01", "2026-12-31",
					at("2026-10-19", "+02:00", c.end)+" S",
					at("2026-10-26", "+01:00", c.end)+" S",
					at("2026-11-16", "+01:00", c.end)+" Renamed",
					"2026-11-23T16:00:00+01:00/2026-11-23T17:00:00+01:00 Moved",
					at("2026-11-30", "+01:00", c.long)+" Long",
					at("2026-12-07", "+01:00", c.end)+" S",
					at("2026-12-14", "+01:00", c.end)+" S")
			}
		})
	}
}

func TestRetimeSeriesPastMidnightAndAllDay(t *testing.T) {
	b := startServer(t)
	b.seedSeries(t, []string{"DTSTART;TZID=Europe/Madrid:20261201T220000", "DTEND;TZID=Europe/Madrid:20261202T020000", "RRULE:FREQ=DAILY;COUNT=20"})
	mustCall[eventResult](t, handleUpdateEvent, map[string]any{"id": seriesPath, "end": "2026-12-10T03:00"})
	wantListed(t, "2026-12-01", "2026-12-01", "2026-12-01T22:00:00+01:00/2026-12-02T03:00:00+01:00")
	mustCall[eventResult](t, handleUpdateEvent, map[string]any{"id": seriesPath, "end": "2026-12-10T23:30"})
	wantListed(t, "2026-12-01", "2026-12-01", "2026-12-01T22:00:00+01:00/2026-12-01T23:30:00+01:00")

	b.seedSeries(t, []string{"DTSTART;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY", "EXDATE;VALUE=DATE:20261012"})
	mustCall[eventResult](t, handleUpdateEvent, map[string]any{"id": seriesPath, "start": "2026-11-02", "end": "2026-11-03"})
	wantListed(t, "2026-10-05", "2026-10-20", "2026-10-05/2026-10-06", "2026-10-19/2026-10-20")
}

// A date or a local time as UNTIL is in the series' zone: the last occurrence
// counts also where that moment is past midnight UTC.
func TestUntilIsInTheSeriesZone(t *testing.T) {
	b := startServer(t)
	svc.loc = mustLoad("America/Bogota")
	for name, tc := range map[string]struct {
		props []string
		want  []string
	}{
		"all-day": {[]string{"DTSTART;VALUE=DATE:20261229", "RRULE:FREQ=DAILY;UNTIL=20261231"},
			[]string{"2026-12-29/2026-12-29", "2026-12-30/2026-12-30", "2026-12-31/2026-12-31"}},
		"local time": {[]string{"DTSTART;TZID=America/Bogota:20261230T200000", "DURATION:PT1H", "RRULE:FREQ=DAILY;UNTIL=20261231T200000"},
			[]string{"2026-12-30T20:00:00-05:00/2026-12-30T21:00:00-05:00", "2026-12-31T20:00:00-05:00/2026-12-31T21:00:00-05:00"}},
		"a date for a timed series": {[]string{"DTSTART;TZID=America/Bogota:20261230T200000", "DURATION:PT1H", "RRULE:FREQ=DAILY;UNTIL=20261231"},
			[]string{"2026-12-30T20:00:00-05:00/2026-12-30T21:00:00-05:00", "2026-12-31T20:00:00-05:00/2026-12-31T21:00:00-05:00"}},
		"utc": {[]string{"DTSTART;TZID=America/Bogota:20261230T200000", "DURATION:PT1H", "RRULE:FREQ=DAILY;UNTIL=20261231T010000Z"},
			[]string{"2026-12-30T20:00:00-05:00/2026-12-30T21:00:00-05:00"}},
	} {
		t.Run(name, func(t *testing.T) {
			b.seedSeries(t, tc.props)
			wantListed(t, "2026-12-20", "2027-01-10", tc.want...)
		})
	}
}

// A server that applies the time range places dates in a zone of its own, UTC
// here, so the edges of the range need the wider query.
func TestAllDayEventAtTheEdgeOfTheRange(t *testing.T) {
	b := startServer(t)
	b.applyRange = true
	b.seed(t, personalPath+"day.ics", "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
		"BEGIN:VEVENT", "UID:day@test", "DTSTAMP:20260101T000000Z", "DTSTART;VALUE=DATE:20261226", "DTEND;VALUE=DATE:20261227", "SUMMARY:Day", "END:VEVENT", "END:VCALENDAR")
	wantListed(t, "2026-12-26T00:00", "2026-12-26T00:30", "2026-12-26/2026-12-26 Day")
	svc.loc = mustLoad("America/Bogota")
	wantListed(t, "2026-12-26T22:00", "2026-12-26T23:00", "2026-12-26/2026-12-26 Day")
	// The wider query does not let other days into the answer.
	wantListed(t, "2026-12-27", "2026-12-27")
}

// An event that does not parse is noted and the rest of its calendar listed.
func TestUnreadableEventIsNoted(t *testing.T) {
	b := startServer(t)
	h := &caldav.Handler{Backend: b}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.Code)
		// A property line without its colon is not iCalendar.
		_, _ = w.Write(bytes.ReplaceAll(rec.Body.Bytes(), []byte("SUMMARY:Broken"), []byte("SUMMARY Broken")))
	}))
	t.Cleanup(srv.Close)
	s, err := newService(serviceConfig{URL: srv.URL + "/", Location: madrid})
	if err != nil {
		t.Fatal(err)
	}
	s.now = svc.now
	svc = s

	event := func(path, summary string) {
		b.seed(t, path, "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN",
			"BEGIN:VEVENT", "UID:"+summary+"@test", "DTSTAMP:20260101T000000Z", "DTSTART:20261201T100000Z", "DURATION:PT1H", "SUMMARY:"+summary, "END:VEVENT", "END:VCALENDAR")
	}
	event(personalPath+"good.ics", "Good")
	event(personalPath+"broken.ics", "Broken")
	list := mustCall[eventList](t, handleListEvents, map[string]any{"start": "2026-12-01", "end": "2026-12-01", "calendar": "Personal"})
	if list.Count != 1 || list.Events[0].Summary != "Good" {
		t.Errorf("events = %+v", list.Events)
	}
	if len(list.Notes) != 1 || !strings.Contains(list.Notes[0], "Personal") || !strings.Contains(list.Notes[0], "broken.ics") {
		t.Errorf("notes = %v", list.Notes)
	}
	// With nothing readable the call fails instead of showing an empty day.
	if err := b.DeleteCalendarObject(context.Background(), personalPath+"good.ics"); err != nil {
		t.Fatal(err)
	}
	if text, isErr := call(t, handleListEvents, map[string]any{"start": "2026-12-01", "end": "2026-12-01", "calendar": "Personal"}); !isErr {
		t.Errorf("a calendar with no readable event listed as %s", text)
	}
}

// Clients serialize optional arguments left out as null.
func TestNullTimesCountAsNotGiven(t *testing.T) {
	b := startServer(t)
	ev := mustCall[eventResult](t, handleCreateEvent, map[string]any{"summary": "Call", "start": "2026-12-02T10:00", "end": "2026-12-02T10:30", "duration_minutes": nil}).Event
	if ev.End != "2026-12-02T10:30:00+01:00" {
		t.Errorf("created %+v", ev)
	}
	if day := mustCall[eventResult](t, handleCreateEvent, map[string]any{"summary": "Day", "start": "2026-12-02", "end": nil, "duration_minutes": nil}).Event; !day.AllDay {
		t.Errorf("created %+v", day)
	}
	ev = mustCall[eventResult](t, handleUpdateEvent, map[string]any{"id": ev.ID, "summary": "Call 2", "start": nil, "end": "2026-12-02T11:00", "duration_minutes": nil}).Event
	if ev.Summary != "Call 2" || ev.Start != "2026-12-02T10:00:00+01:00" || ev.End != "2026-12-02T11:00:00+01:00" {
		t.Errorf("updated %+v", ev)
	}
	etag := b.object(ev.ID).ETag
	if text, isErr := call(t, handleUpdateEvent, map[string]any{"id": ev.ID, "start": nil, "end": "", "duration_minutes": nil}); !isErr || !strings.Contains(text, "nothing to change") {
		t.Errorf("an update with nothing in it: %s", text)
	}
	if text, isErr := call(t, handleUpdateEvent, map[string]any{"id": ev.ID, "start": 5.0}); !isErr {
		t.Errorf("a number as start: %s", text)
	}
	if b.object(ev.ID).ETag != etag {
		t.Error("the event was written")
	}
}
