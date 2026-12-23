package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
	"github.com/kahz12/droidmcp/internal/core"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	defaultCallTimeout = 30 * time.Second
	maxCallTimeout     = 120 * time.Second

	defaultListSpan  = 7 * 24 * time.Hour
	maxListSpan      = 366 * 24 * time.Hour
	defaultFreeSpan  = 24 * time.Hour
	maxFreeSpan      = 62 * 24 * time.Hour
	defaultMaxEvents = 200
	maxEvents        = 1000
	defaultEventLen  = time.Hour
	maxEventMinutes  = 366 * 24 * 60
	defaultMinFree   = 30
	maxFreeSlots     = 500
	// maxUnreadableNotes bounds the notes about events that cannot be parsed,
	// per calendar.
	maxUnreadableNotes = 20
	maxSummaryRunes    = 1000
	maxTextRunes       = 20000
	productID          = "-//DroidMCP//mcp-calendar//EN"
)

// svc is the server's CalDAV connection, set in main (and by tests).
var svc *service

func callContext(ctx context.Context, req mcp.CallToolRequest) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, core.TimeoutArg(req, defaultCallTimeout, maxCallTimeout))
}

// toolError turns a failure into the tool's error result, saying plainly when
// the call ran out of time.
func toolError(ctx context.Context, err error) (*mcp.CallToolResult, error) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mcp.NewToolResultError(fmt.Sprintf("the CalDAV server did not answer in time (%v); raise timeout_seconds or try again", err)), nil
	}
	return mcp.NewToolResultError(err.Error()), nil
}

// ifMatch is the If-Match value for an ETag go-webdav returned unquoted.
func ifMatch(etag string) webdav.ConditionalMatch {
	if etag == "" {
		return ""
	}
	return webdav.ConditionalMatch(strconv.Quote(etag))
}

// withNotes adds notes to a result when there are any: what could not be read
// (a calendar, an event) without failing the whole call.
func withNotes(result map[string]any, notes []string) map[string]any {
	if len(notes) > 0 {
		result["notes"] = notes
	}
	return result
}

type calendarView struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
	ReadOnly    bool   `json:"read_only"`
	Default     bool   `json:"default,omitempty"`
}

func handleListCalendars(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := callContext(ctx, req)
	defer cancel()
	cals, err := svc.calendars(ctx, true)
	if err != nil {
		return toolError(ctx, err)
	}
	def, defErr := svc.writableCalendar(ctx, "")
	out := make([]calendarView, len(cals))
	for i, c := range cals {
		out[i] = calendarView{
			Path:        c.Path,
			Name:        calendarName(c),
			Description: c.Description,
			Color:       c.Color,
			ReadOnly:    c.ReadOnly,
			Default:     defErr == nil && c.Path == def.Path,
		}
	}
	result := map[string]any{"time_zone": svc.loc.String(), "count": len(out), "calendars": out}
	if defErr != nil {
		result["note"] = "no default calendar for create_event: " + defErr.Error()
	}
	return core.JSONResult(result)
}

// fetchOccurrences runs a calendar-query for VEVENTs meeting [from, to) on
// each calendar and expands what comes back. A calendar that fails is noted
// and skipped, and so is an event the server returns that cannot be parsed;
// only when every calendar fails is the call an error.
func (s *service) fetchOccurrences(ctx context.Context, cals []caldav.Calendar, from, to time.Time) ([]eventView, []string, error) {
	var views []eventView
	var notes []string
	var lastErr error
	failed := 0
	for _, c := range cals {
		// No comp in the request: the server returns whole calendar objects,
		// overridden instances included, which the expansion needs. The server
		// places all-day events and times without a zone in a zone of its own
		// choosing, up to a day away from ours, so the query is a day wider on
		// each side and the expansion keeps what meets the range.
		objs, err := s.client.QueryCalendar(ctx, c.Path, &caldav.CalendarQuery{
			CompFilter: caldav.CompFilter{
				Name:  ical.CompCalendar,
				Comps: []caldav.CompFilter{{Name: ical.CompEvent, Start: from.UTC().AddDate(0, 0, -1), End: to.UTC().AddDate(0, 0, 1)}},
			},
		})
		if err != nil && ctx.Err() != nil {
			return nil, nil, err
		}
		// Events that parse come back along with the error about the others.
		if err != nil && len(objs) > 0 {
			notes = append(notes, unreadableNotes(calendarName(c), err)...)
		} else if err != nil {
			failed++
			lastErr = err
			notes = append(notes, fmt.Sprintf("calendar %q could not be read: %v", calendarName(c), err))
			continue
		}
		for _, o := range objs {
			views = append(views, occurrences(o, calendarName(c), from, to, s.loc, &notes)...)
		}
	}
	if failed > 0 && failed == len(cals) {
		return nil, nil, lastErr
	}
	sortViews(views)
	return views, notes, nil
}

// unreadableNotes says which events of a calendar could not be read, given
// the joined error the CalDAV client returns next to the readable ones.
func unreadableNotes(calendar string, err error) []string {
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	var notes []string
	for i, e := range errs {
		if i == maxUnreadableNotes {
			notes = append(notes, fmt.Sprintf("calendar %q: %d more events could not be read", calendar, len(errs)-i))
			break
		}
		notes = append(notes, fmt.Sprintf("calendar %q: an event could not be read: %v", calendar, e))
	}
	return notes
}

func handleListEvents(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := callContext(ctx, req)
	defer cancel()
	from, to, err := rangeArgs(req.GetString("start", ""), req.GetString("end", ""), svc.now(), defaultListSpan, maxListSpan, svc.loc)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	limit := req.GetInt("max_results", defaultMaxEvents)
	if limit <= 0 {
		limit = defaultMaxEvents
	}
	limit = min(limit, maxEvents)
	cals, err := svc.selectCalendars(ctx, req.GetString("calendar", ""))
	if err != nil {
		return toolError(ctx, err)
	}
	views, notes, err := svc.fetchOccurrences(ctx, cals, from, to)
	if err != nil {
		return toolError(ctx, err)
	}
	if q := strings.ToLower(strings.TrimSpace(req.GetString("query", ""))); q != "" {
		kept := views[:0]
		for _, v := range views {
			if strings.Contains(strings.ToLower(v.Summary+"\n"+v.Description+"\n"+v.Location), q) {
				kept = append(kept, v)
			}
		}
		views = kept
	}
	truncated := len(views) > limit
	if truncated {
		views = views[:limit]
	}
	if views == nil {
		views = []eventView{}
	}
	return core.JSONResult(withNotes(map[string]any{
		"time_zone": svc.loc.String(),
		"start":     formatTime(from, svc.loc),
		"end":       formatTime(to, svc.loc),
		"count":     len(views),
		"truncated": truncated,
		"events":    views,
	}, notes))
}

// eventSpan reads start, end and duration_minutes for create_event: a date
// start makes an all-day event whose end, also a date, is its last day; a
// timed event ends at end, after duration_minutes, or an hour after start.
func eventSpan(startArg, endArg string, durMinutes int, hasDur bool, loc *time.Location) (start, end time.Time, allDay bool, err error) {
	sw, err := parseWhen(startArg, loc)
	if err != nil {
		return start, end, false, fmt.Errorf("start: %w", err)
	}
	start, allDay = sw.t, sw.date
	if endArg != "" && hasDur {
		return start, end, allDay, errors.New("give end or duration_minutes, not both")
	}
	switch {
	case endArg != "":
		ew, err := parseWhen(endArg, loc)
		if err != nil {
			return start, end, allDay, fmt.Errorf("end: %w", err)
		}
		if ew.date != allDay {
			return start, end, allDay, errors.New("start and end must both be dates (an all-day event) or both times")
		}
		end = ew.t
		if allDay {
			end = end.AddDate(0, 0, 1)
		}
	case hasDur:
		if allDay {
			return start, end, allDay, errors.New("duration_minutes does not apply to an all-day event; give end as its last day")
		}
		if durMinutes <= 0 || durMinutes > maxEventMinutes {
			return start, end, allDay, fmt.Errorf("duration_minutes must be between 1 and %d", maxEventMinutes)
		}
		end = start.Add(time.Duration(durMinutes) * time.Minute)
	case allDay:
		end = start.AddDate(0, 0, 1)
	default:
		end = start.Add(defaultEventLen)
	}
	if !end.After(start) {
		return start, end, allDay, errors.New("end must be after start")
	}
	return start, end, allDay, nil
}

// setTimes writes DTSTART and DTEND (dropping any DURATION) of an event that
// does not recur; setSpan does it for a series. An all-day event gets DATE
// values. A timed one keeps the zone its DTSTART already names when that zone
// is known, so clients go on showing it in the zone it was created in; otherwise
// it is written in UTC, which needs no VTIMEZONE.
func setTimes(ev *ical.Component, start, end time.Time, allDay bool, loc *time.Location) {
	ev.Props.Del(ical.PropDuration)
	if allDay {
		ev.Props.SetDate(ical.PropDateTimeStart, start.In(loc))
		ev.Props.SetDate(ical.PropDateTimeEnd, end.In(loc))
		return
	}
	var tzid string
	var zone *time.Location
	if old := ev.Props.Get(ical.PropDateTimeStart); old != nil {
		if id := old.Params.Get(ical.PropTimezoneID); id != "" {
			if z := tzidLocation(id, nil); z != nil {
				tzid, zone = id, z
			}
		}
	}
	for name, t := range map[string]time.Time{ical.PropDateTimeStart: start, ical.PropDateTimeEnd: end} {
		prop := ical.NewProp(name)
		if zone != nil {
			prop.Params.Set(ical.PropTimezoneID, tzid)
			prop.Value = t.In(zone).Format(icalDateTime)
		} else {
			prop.Value = t.UTC().Format(icalDateTimeUTC)
		}
		ev.Props.Set(prop)
	}
}

func newUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b) + "@droidmcp", nil
}

// textArg reads an optional text argument: ok reports whether it was given at
// all (as a string), so "" can clear a field.
func textArg(req mcp.CallToolRequest, name string, maxRunes int) (value string, ok bool, err error) {
	raw, present := req.GetArguments()[name]
	if !present || raw == nil {
		return "", false, nil
	}
	s, isString := raw.(string)
	if !isString {
		return "", false, fmt.Errorf("%s must be a string", name)
	}
	if n := len([]rune(s)); n > maxRunes {
		return "", false, fmt.Errorf("%s is too long: %d characters, max %d", name, n, maxRunes)
	}
	return s, true, nil
}

func handleCreateEvent(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := callContext(ctx, req)
	defer cancel()
	summary, _, err := textArg(req, "summary", maxSummaryRunes)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if summary = strings.TrimSpace(summary); summary == "" {
		return mcp.NewToolResultError("summary is required"), nil
	}
	startArg := strings.TrimSpace(req.GetString("start", ""))
	if startArg == "" {
		return mcp.NewToolResultError("start is required"), nil
	}
	// A JSON null counts as not given, as in timeChangeArgs.
	hasDur := req.GetArguments()["duration_minutes"] != nil
	start, end, allDay, err := eventSpan(startArg, strings.TrimSpace(req.GetString("end", "")), req.GetInt("duration_minutes", 0), hasDur, svc.loc)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	description, _, err := textArg(req, "description", maxTextRunes)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	location, _, err := textArg(req, "location", maxTextRunes)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	cal, err := svc.writableCalendar(ctx, req.GetString("calendar", ""))
	if err != nil {
		return toolError(ctx, err)
	}
	uid, err := newUID()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	now := svc.now().UTC()
	ev := ical.NewEvent()
	ev.Props.SetText(ical.PropUID, uid)
	ev.Props.SetDateTime(ical.PropDateTimeStamp, now)
	ev.Props.SetDateTime(ical.PropCreated, now)
	ev.Props.SetDateTime(ical.PropLastModified, now)
	ev.Props.SetText(ical.PropSummary, summary)
	if description != "" {
		ev.Props.SetText(ical.PropDescription, description)
	}
	if location != "" {
		ev.Props.SetText(ical.PropLocation, location)
	}
	setTimes(ev.Component, start, end, allDay, svc.loc)
	obj := ical.NewCalendar()
	obj.Props.SetText(ical.PropVersion, "2.0")
	obj.Props.SetText(ical.PropProductID, productID)
	obj.Children = append(obj.Children, ev.Component)

	id := strings.TrimSuffix(cal.Path, "/") + "/" + strings.TrimSuffix(uid, "@droidmcp") + ".ics"
	sctx, status := withStatus(ctx)
	// If-None-Match: * — never overwrite an existing event.
	if _, err := svc.client.PutCalendarObject(sctx, id, obj, &caldav.PutCalendarObjectOptions{IfNoneMatch: "*"}); err != nil {
		if status.code == http.StatusPreconditionFailed {
			return mcp.NewToolResultError("an event already exists at " + id + "; try again"), nil
		}
		return toolError(ctx, fmt.Errorf("create the event in %q: %w", calendarName(cal), err))
	}
	return core.JSONResult(map[string]any{
		"created": true,
		"event":   newView(id, calendarName(cal), ev.Component, start, end, allDay, svc.loc),
	})
}

// fetchEvent reads the calendar object at id, failing clearly when there is
// none, and returns it with its main VEVENT (the one without RECURRENCE-ID:
// the event itself, or the master of a recurring series).
func fetchEvent(ctx context.Context, id string) (*caldav.CalendarObject, *ical.Component, error) {
	sctx, status := withStatus(ctx)
	obj, err := svc.client.GetCalendarObject(sctx, id)
	if err != nil {
		if status.code == http.StatusNotFound {
			return nil, nil, fmt.Errorf("no event with id %q (deleted, or moved by another client?)", id)
		}
		return nil, nil, err
	}
	for _, child := range obj.Data.Children {
		if child.Name == ical.CompEvent && child.Props.Get(ical.PropRecurrenceID) == nil {
			return obj, child, nil
		}
	}
	return nil, nil, fmt.Errorf("%q holds no event this server can edit (only changed instances of a series)", id)
}

// timeChange is what update_event is asked to do with an event's times. What
// was not given is nil, or zero for minutes.
type timeChange struct {
	start, end *when
	minutes    int
}

// timeChangeArgs reads start, end and duration_minutes. A JSON null or an
// empty string counts as not given: clients routinely serialize an omitted
// optional argument that way.
func timeChangeArgs(req mcp.CallToolRequest, loc *time.Location) (ch timeChange, given bool, err error) {
	for _, a := range []struct {
		name string
		dst  **when
	}{{"start", &ch.start}, {"end", &ch.end}} {
		s, _, err := textArg(req, a.name, maxSummaryRunes)
		if err != nil {
			return ch, false, err
		}
		if strings.TrimSpace(s) == "" {
			continue
		}
		w, err := parseWhen(s, loc)
		if err != nil {
			return ch, false, fmt.Errorf("%s: %w", a.name, err)
		}
		*a.dst = &w
	}
	if raw := req.GetArguments()["duration_minutes"]; raw != nil {
		minutes, ok := raw.(float64)
		if !ok || minutes != float64(int(minutes)) || minutes <= 0 || minutes > maxEventMinutes {
			return ch, false, fmt.Errorf("duration_minutes must be a whole number between 1 and %d", maxEventMinutes)
		}
		ch.minutes = int(minutes)
	}
	if ch.end != nil && ch.minutes > 0 {
		return ch, false, errors.New("give end or duration_minutes, not both")
	}
	return ch, ch.start != nil || ch.end != nil || ch.minutes > 0, nil
}

// newEnd is the end that end or duration_minutes gives an event starting at
// start. One of them must be set.
func (ch timeChange) newEnd(start time.Time, allDay bool) (time.Time, error) {
	var end time.Time
	switch {
	case ch.end != nil:
		if ch.end.date != allDay {
			return end, errors.New("start and end must both be dates (an all-day event) or both times")
		}
		end = ch.end.t
		if allDay {
			end = end.AddDate(0, 0, 1)
		}
	case allDay:
		return end, errors.New("duration_minutes does not apply to an all-day event; give end as its last day")
	default:
		end = start.Add(time.Duration(ch.minutes) * time.Minute)
	}
	if !end.After(start) {
		return end, errors.New("end must be after start")
	}
	return end, nil
}

// retime applies a time change to an event that does not recur, keeping what
// is not given: a new start alone keeps the event's length.
func retime(ev *ical.Component, ch timeChange, loc *time.Location) error {
	oldStart, oldEnd, oldAllDay, err := eventTimes(ev, loc)
	if err != nil {
		return err
	}
	start, allDay := oldStart, oldAllDay
	if ch.start != nil {
		start, allDay = ch.start.t, ch.start.date
	}
	var end time.Time
	switch {
	case ch.end != nil || ch.minutes > 0:
		if end, err = ch.newEnd(start, allDay); err != nil {
			return err
		}
	case allDay == oldAllDay:
		end = lengthOf(oldStart, oldEnd, allDay).after(start)
	case allDay:
		end = start.AddDate(0, 0, 1)
	default:
		end = start.Add(defaultEventLen)
	}
	setTimes(ev, start, end, allDay, loc)
	return nil
}

func handleUpdateEvent(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := callContext(ctx, req)
	defer cancel()
	id, err := req.RequireString("id")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	cal, err := svc.eventCalendar(ctx, id)
	if err != nil {
		return toolError(ctx, err)
	}
	if cal.ReadOnly {
		return mcp.NewToolResultError(fmt.Sprintf("calendar %q is read-only for this account", calendarName(cal))), nil
	}
	obj, ev, err := fetchEvent(ctx, id)
	if err != nil {
		return toolError(ctx, err)
	}

	changed := false
	if s, ok, err := textArg(req, "summary", maxSummaryRunes); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	} else if ok {
		if s = strings.TrimSpace(s); s == "" {
			return mcp.NewToolResultError("summary cannot be empty"), nil
		}
		ev.Props.SetText(ical.PropSummary, s)
		changed = true
	}
	for _, f := range []struct{ arg, prop string }{{"description", ical.PropDescription}, {"location", ical.PropLocation}} {
		s, ok, err := textArg(req, f.arg, maxTextRunes)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if !ok {
			continue
		}
		if s == "" {
			ev.Props.Del(f.prop)
		} else {
			ev.Props.SetText(f.prop, s)
		}
		changed = true
	}
	ch, given, err := timeChangeArgs(req, svc.loc)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if given {
		if isSeries(ev) {
			err = retimeSeries(obj.Data, ev, ch, svc.loc)
		} else {
			err = retime(ev, ch, svc.loc)
		}
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		changed = true
	}
	if !changed {
		return mcp.NewToolResultError("nothing to change: give summary, description, location, start, end or duration_minutes"), nil
	}

	// SEQUENCE tells other clients (and invitees) this is a newer version.
	seq := 0
	if p := ev.Props.Get(ical.PropSequence); p != nil {
		seq, _ = p.Int()
	}
	seqProp := ical.NewProp(ical.PropSequence)
	seqProp.Value = strconv.Itoa(seq + 1)
	ev.Props.Set(seqProp)
	now := svc.now().UTC()
	ev.Props.SetDateTime(ical.PropDateTimeStamp, now)
	ev.Props.SetDateTime(ical.PropLastModified, now)

	sctx, status := withStatus(ctx)
	// If-Match: the event as it was read, so a change made meanwhile on the
	// phone or another client is not overwritten.
	if _, err := svc.client.PutCalendarObject(sctx, id, obj.Data, &caldav.PutCalendarObjectOptions{IfMatch: ifMatch(obj.ETag)}); err != nil {
		if status.code == http.StatusPreconditionFailed {
			return mcp.NewToolResultError("the event changed on the server after it was read; call update_event again"), nil
		}
		return toolError(ctx, fmt.Errorf("update the event: %w", err))
	}
	start, end, allDay, err := eventTimes(ev, svc.loc)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	view := newView(id, calendarName(cal), ev, start, end, allDay, svc.loc)
	view.Recurring = isSeries(ev)
	return core.JSONResult(map[string]any{"updated": true, "event": view})
}

func handleDeleteEvent(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := callContext(ctx, req)
	defer cancel()
	id, err := req.RequireString("id")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	cal, err := svc.eventCalendar(ctx, id)
	if err != nil {
		return toolError(ctx, err)
	}
	if cal.ReadOnly {
		return mcp.NewToolResultError(fmt.Sprintf("calendar %q is read-only for this account", calendarName(cal))), nil
	}
	obj, ev, err := fetchEvent(ctx, id)
	if err != nil {
		return toolError(ctx, err)
	}
	summary, _ := ev.Props.Text(ical.PropSummary)

	sctx, status := withStatus(ctx)
	if err := svc.client.RemoveAll(sctx, id, &webdav.RemoveAllOptions{IfMatch: ifMatch(obj.ETag)}); err != nil {
		if status.code == http.StatusPreconditionFailed {
			return mcp.NewToolResultError("the event changed on the server after it was read; list it again before deleting"), nil
		}
		return toolError(ctx, fmt.Errorf("delete the event: %w", err))
	}
	// Read it back: the deletion counts as confirmed only when the server
	// answers 404 (or 410) for the event's path.
	out := map[string]any{"deleted": true, "id": id, "summary": summary, "calendar": calendarName(cal), "series": isSeries(ev)}
	vctx, vstatus := withStatus(ctx)
	if _, err := svc.client.GetCalendarObject(vctx, id); err == nil {
		return mcp.NewToolResultError("the server accepted the deletion but still returns the event"), nil
	} else if vstatus.code == http.StatusNotFound || vstatus.code == http.StatusGone {
		out["verified"] = true
	} else {
		out["verified"] = false
		out["note"] = "could not read the event back to confirm: " + err.Error()
	}
	return core.JSONResult(out)
}

type busyBlock struct {
	Start  string   `json:"start"`
	End    string   `json:"end"`
	Events []string `json:"events"`

	start, end time.Time
}

type freeSlot struct {
	Start   string `json:"start"`
	End     string `json:"end"`
	Minutes int    `json:"minutes"`
}

// busyBlocks merges the busy occurrences into disjoint blocks clipped to
// [from, to). views must be sorted by start.
func busyBlocks(views []eventView, from, to time.Time) []busyBlock {
	var out []busyBlock
	for _, v := range views {
		if !v.busy {
			continue
		}
		s, e := v.start, v.end
		if s.Before(from) {
			s = from
		}
		if e.After(to) {
			e = to
		}
		if !e.After(s) {
			continue
		}
		if n := len(out); n > 0 && !s.After(out[n-1].end) {
			if e.After(out[n-1].end) {
				out[n-1].end = e
			}
			out[n-1].Events = append(out[n-1].Events, v.Summary)
			continue
		}
		out = append(out, busyBlock{start: s, end: e, Events: []string{v.Summary}})
	}
	return out
}

// dayWindow is the part of each day free slots may fall in, as minutes after
// midnight on the wall clock (so 09:00 stays 09:00 on a daylight-saving
// change day); a zero window means the whole day.
type dayWindow struct{ from, to int }

func parseClock(s string) (int, error) {
	if s == "24:00" {
		return 24 * 60, nil
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a time of day (HH:MM)", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// freeSlots returns the gaps between the busy blocks in [from, to), cut to
// the daily window when one is set, that last at least minFree.
func freeSlots(busy []busyBlock, from, to time.Time, win dayWindow, minFree time.Duration, loc *time.Location) []freeSlot {
	var gaps [][2]time.Time
	cursor := from
	for _, b := range busy {
		if b.start.After(cursor) {
			gaps = append(gaps, [2]time.Time{cursor, b.start})
		}
		if b.end.After(cursor) {
			cursor = b.end
		}
	}
	if to.After(cursor) {
		gaps = append(gaps, [2]time.Time{cursor, to})
	}
	var out []freeSlot
	add := func(s, e time.Time) {
		if e.Sub(s) >= minFree && e.After(s) {
			out = append(out, freeSlot{Start: formatTime(s, loc), End: formatTime(e, loc), Minutes: int(e.Sub(s) / time.Minute)})
		}
	}
	for _, g := range gaps {
		if win == (dayWindow{}) {
			add(g[0], g[1])
			continue
		}
		local := g[0].In(loc)
		for day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc); day.Before(g[1]); day = day.AddDate(0, 0, 1) {
			ws := time.Date(day.Year(), day.Month(), day.Day(), 0, win.from, 0, 0, loc)
			we := time.Date(day.Year(), day.Month(), day.Day(), 0, win.to, 0, 0, loc)
			s, e := g[0], g[1]
			if ws.After(s) {
				s = ws
			}
			if we.Before(e) {
				e = we
			}
			add(s, e)
		}
	}
	return out
}

func handleCheckAvailability(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := callContext(ctx, req)
	defer cancel()
	from, to, err := rangeArgs(req.GetString("start", ""), req.GetString("end", ""), svc.now(), defaultFreeSpan, maxFreeSpan, svc.loc)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	minFree := req.GetInt("min_free_minutes", defaultMinFree)
	if minFree < 1 || minFree > 24*60 {
		return mcp.NewToolResultError("min_free_minutes must be between 1 and 1440"), nil
	}
	var win dayWindow
	dayStart, dayEnd := strings.TrimSpace(req.GetString("day_start", "")), strings.TrimSpace(req.GetString("day_end", ""))
	if (dayStart == "") != (dayEnd == "") {
		return mcp.NewToolResultError("give day_start and day_end together"), nil
	}
	if dayStart != "" {
		if win.from, err = parseClock(dayStart); err != nil {
			return mcp.NewToolResultError("day_start: " + err.Error()), nil
		}
		if win.to, err = parseClock(dayEnd); err != nil {
			return mcp.NewToolResultError("day_end: " + err.Error()), nil
		}
		if win.to <= win.from {
			return mcp.NewToolResultError("day_end must be after day_start"), nil
		}
	}
	cals, err := svc.selectCalendars(ctx, req.GetString("calendars", ""))
	if err != nil {
		return toolError(ctx, err)
	}
	views, notes, err := svc.fetchOccurrences(ctx, cals, from, to)
	if err != nil {
		return toolError(ctx, err)
	}
	busy := busyBlocks(views, from, to)
	for i := range busy {
		busy[i].Start, busy[i].End = formatTime(busy[i].start, svc.loc), formatTime(busy[i].end, svc.loc)
	}
	free := freeSlots(busy, from, to, win, time.Duration(minFree)*time.Minute, svc.loc)
	total := 0
	for _, f := range free {
		total += f.Minutes
	}
	truncated := len(free) > maxFreeSlots
	if truncated {
		free = free[:maxFreeSlots]
	}
	if busy == nil {
		busy = []busyBlock{}
	}
	if free == nil {
		free = []freeSlot{}
	}
	return core.JSONResult(withNotes(map[string]any{
		"time_zone":    svc.loc.String(),
		"start":        formatTime(from, svc.loc),
		"end":          formatTime(to, svc.loc),
		"busy":         busy,
		"free":         free,
		"free_minutes": total,
		"truncated":    truncated,
	}, notes))
}
