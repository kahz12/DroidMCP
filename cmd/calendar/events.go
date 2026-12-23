package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav/caldav"
	"github.com/teambition/rrule-go"
)

const (
	dateLayout      = "2006-01-02"
	icalDate        = "20060102"
	icalDateTime    = "20060102T150405"
	icalDateTimeUTC = "20060102T150405Z"

	// maxExpansion bounds how many occurrences of one recurring event are
	// generated for a call. rrule iterates from the series' first start, so a
	// dense rule that began long ago (every minute for years) would otherwise
	// spin; the event is then reported in the result's notes instead.
	maxExpansion = 100_000
)

// eventView is an event occurrence as the tools return it. Times are in the
// server's time zone; an all-day event has dates, and End is its last day.
type eventView struct {
	ID           string `json:"id"`
	Calendar     string `json:"calendar"`
	UID          string `json:"uid,omitempty"`
	Summary      string `json:"summary"`
	Description  string `json:"description,omitempty"`
	Location     string `json:"location,omitempty"`
	Start        string `json:"start"`
	End          string `json:"end"`
	AllDay       bool   `json:"all_day"`
	Status       string `json:"status,omitempty"`
	Recurring    bool   `json:"recurring,omitempty"`
	RecurrenceID string `json:"recurrence_id,omitempty"`

	start, end time.Time // the occurrence, for sorting and availability
	busy       bool      // blocks time in check_availability
}

// when is a point in time from a tool argument: a moment, or a whole day.
type when struct {
	t    time.Time
	date bool
}

// parseWhen reads a time argument: RFC 3339 with an offset, a local date-time
// without one (interpreted in loc), or a date alone.
func parseWhen(s string, loc *time.Location) (when, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return when{t: t}, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return when{t: t}, nil
		}
	}
	if t, err := time.ParseInLocation(dateLayout, s, loc); err == nil {
		return when{t: t, date: true}, nil
	}
	return when{}, fmt.Errorf("%q is not a time: use 2026-12-01T10:00:00+01:00, 2026-12-01T10:00 (server time zone) or 2026-12-01 (whole day)", s)
}

// rangeArgs reads a [start, end) range. A date alone covers its whole day, so
// "2026-12-01" to "2026-12-01" is that day. defStart and defSpan apply when
// start or end is missing.
func rangeArgs(startArg, endArg string, defStart time.Time, defSpan, maxSpan time.Duration, loc *time.Location) (time.Time, time.Time, error) {
	from, to := defStart, time.Time{}
	if startArg != "" {
		w, err := parseWhen(startArg, loc)
		if err != nil {
			return from, to, fmt.Errorf("start: %w", err)
		}
		from = w.t
	}
	if endArg != "" {
		w, err := parseWhen(endArg, loc)
		if err != nil {
			return from, to, fmt.Errorf("end: %w", err)
		}
		to = w.t
		if w.date {
			to = to.AddDate(0, 0, 1)
		}
	} else {
		to = from.Add(defSpan)
	}
	if !to.After(from) {
		return from, to, fmt.Errorf("end (%s) must be after start (%s)", formatTime(to, loc), formatTime(from, loc))
	}
	if to.Sub(from) > maxSpan {
		return from, to, fmt.Errorf("the range is longer than %d days; ask for a shorter one", int(maxSpan/(24*time.Hour)))
	}
	return from, to, nil
}

func formatTime(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(time.RFC3339)
}

// windowsZones maps the Windows zone names Outlook and Exchange write in TZID
// to IANA zones, for the most common ones. Others fall back to the server's
// zone (see tzidLocation).
var windowsZones = map[string]string{
	"UTC":                             "UTC",
	"GMT Standard Time":               "Europe/London",
	"W. Europe Standard Time":         "Europe/Berlin",
	"Romance Standard Time":           "Europe/Paris",
	"Central Europe Standard Time":    "Europe/Budapest",
	"Central European Standard Time":  "Europe/Warsaw",
	"E. Europe Standard Time":         "Europe/Chisinau",
	"Eastern Standard Time":           "America/New_York",
	"Central Standard Time":           "America/Chicago",
	"Mountain Standard Time":          "America/Denver",
	"Pacific Standard Time":           "America/Los_Angeles",
	"SA Pacific Standard Time":        "America/Bogota",
	"Argentina Standard Time":         "America/Argentina/Buenos_Aires",
	"E. South America Standard Time":  "America/Sao_Paulo",
	"Central America Standard Time":   "America/Guatemala",
	"Central Standard Time (Mexico)":  "America/Mexico_City",
	"Pacific SA Standard Time":        "America/Santiago",
	"Venezuela Standard Time":         "America/Caracas",
	"Tokyo Standard Time":             "Asia/Tokyo",
	"China Standard Time":             "Asia/Shanghai",
	"India Standard Time":             "Asia/Kolkata",
	"AUS Eastern Standard Time":       "Australia/Sydney",
	"Russian Standard Time":           "Europe/Moscow",
	"Turkey Standard Time":            "Europe/Istanbul",
	"South Africa Standard Time":      "Africa/Johannesburg",
	"Atlantic Standard Time":          "America/Halifax",
	"Hawaiian Standard Time":          "Pacific/Honolulu",
	"Alaskan Standard Time":           "America/Anchorage",
	"New Zealand Standard Time":       "Pacific/Auckland",
	"Singapore Standard Time":         "Asia/Singapore",
	"Arabian Standard Time":           "Asia/Dubai",
	"Israel Standard Time":            "Asia/Jerusalem",
	"Egypt Standard Time":             "Africa/Cairo",
	"FLE Standard Time":               "Europe/Kiev",
	"GTB Standard Time":               "Europe/Bucharest",
	"Greenwich Standard Time":         "Atlantic/Reykjavik",
	"Morocco Standard Time":           "Africa/Casablanca",
	"W. Central Africa Standard Time": "Africa/Lagos",
}

// tzidLocation resolves a TZID parameter. Besides IANA names it accepts the
// prefixed forms some clients write ("/mozilla.org/20050126_1/Europe/Madrid",
// "/freeassociation.sourceforge.net/Europe/Madrid") and common Windows names.
// A TZID none of that resolves gives fallback: the reading code passes the
// server's zone, so the time is read as local, and setTimes passes nil to
// learn that the zone is unknown. The VTIMEZONE rules that may define such a
// zone are not evaluated.
func tzidLocation(tzid string, fallback *time.Location) *time.Location {
	if loc, err := time.LoadLocation(tzid); err == nil {
		return loc
	}
	for i := 0; i < len(tzid); i++ {
		if tzid[i] == '/' && i+1 < len(tzid) {
			if loc, err := time.LoadLocation(tzid[i+1:]); err == nil {
				return loc
			}
		}
	}
	if name, ok := windowsZones[tzid]; ok {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return fallback
}

// propTime reads a DATE or DATE-TIME property value. A date is midnight in
// loc; a floating date-time is read in loc. value overrides prop.Value, for
// one entry of a comma-separated EXDATE or RDATE. A value of date length is a
// date even without VALUE=DATE, which some clients leave out.
func propTime(prop *ical.Prop, value string, loc *time.Location) (time.Time, bool, error) {
	if prop.ValueType() == ical.ValueDate || len(value) == len(icalDate) {
		t, err := time.ParseInLocation(icalDate, value, loc)
		return t, true, err
	}
	if strings.HasSuffix(value, "Z") {
		t, err := time.Parse(icalDateTimeUTC, value)
		return t, false, err
	}
	zone := loc
	if tzid := prop.Params.Get(ical.PropTimezoneID); tzid != "" {
		zone = tzidLocation(tzid, loc)
	}
	t, err := time.ParseInLocation(icalDateTime, value, zone)
	return t, false, err
}

// eventTimes returns an event component's start, its end and whether it is an
// all-day event. A missing DTEND comes from DURATION, or is a day after an
// all-day start and the start itself otherwise (RFC 5545 3.6.1).
func eventTimes(ev *ical.Component, loc *time.Location) (start, end time.Time, allDay bool, err error) {
	sp := ev.Props.Get(ical.PropDateTimeStart)
	if sp == nil {
		return start, end, false, fmt.Errorf("event has no DTSTART")
	}
	if start, allDay, err = propTime(sp, sp.Value, loc); err != nil {
		return start, end, false, fmt.Errorf("DTSTART: %w", err)
	}
	switch {
	case ev.Props.Get(ical.PropDateTimeEnd) != nil:
		ep := ev.Props.Get(ical.PropDateTimeEnd)
		if end, _, err = propTime(ep, ep.Value, loc); err != nil {
			return start, end, false, fmt.Errorf("DTEND: %w", err)
		}
	case ev.Props.Get(ical.PropDuration) != nil:
		d, derr := ev.Props.Get(ical.PropDuration).Duration()
		if derr != nil {
			return start, end, false, fmt.Errorf("DURATION: %w", derr)
		}
		end = start.Add(d)
	case allDay:
		end = start.AddDate(0, 0, 1)
	default:
		end = start
	}
	if end.Before(start) {
		end = start
	}
	return start, end, allDay, nil
}

// recurrenceSet builds the occurrences of a recurring event from its RRULE,
// RDATEs and EXDATEs, with start as DTSTART. EXDATE and RDATE may hold
// several comma-separated values; RDATE periods are skipped. It returns nil
// for an event that does not recur.
func recurrenceSet(ev *ical.Component, start time.Time, loc *time.Location) (*rrule.Set, error) {
	opt, err := ev.Props.RecurrenceRule()
	if err != nil {
		return nil, err
	}
	rdates := ev.Props.Values(ical.PropRecurrenceDates)
	if opt == nil && len(rdates) == 0 {
		return nil, nil
	}
	set := &rrule.Set{}
	if opt != nil {
		opt.Dtstart = start
		if v, _, ok := ruleUntil(ev.Props.Get(ical.PropRecurrenceRule).Value); ok {
			if opt.Until, err = untilTime(v, start.Location()); err != nil {
				return nil, fmt.Errorf("UNTIL: %w", err)
			}
		}
		rule, err := rrule.NewRRule(*opt)
		if err != nil {
			return nil, err
		}
		set.RRule(rule)
	}
	set.DTStart(start)
	for _, p := range rdates {
		if p.ValueType() == ical.ValuePeriod {
			continue
		}
		for _, v := range strings.Split(p.Value, ",") {
			if t, _, err := propTime(&p, v, loc); err == nil {
				set.RDate(t)
			}
		}
	}
	for _, p := range ev.Props.Values(ical.PropExceptionDates) {
		for _, v := range strings.Split(p.Value, ",") {
			if t, _, err := propTime(&p, v, loc); err == nil {
				set.ExDate(t)
			}
		}
	}
	return set, nil
}

// overlaps reports whether [start, end) meets [from, to). An event with no
// duration counts when it starts inside the range.
func overlaps(start, end, from, to time.Time) bool {
	if !end.After(start) {
		return !start.Before(from) && start.Before(to)
	}
	return start.Before(to) && end.After(from)
}

// occurrences returns the occurrences of the events in one calendar object
// that meet [from, to). A recurring event is expanded here, with its
// overridden instances (VEVENTs with a RECURRENCE-ID) replacing the generated
// ones, so the result does not depend on the server's expand support. notes
// collects what could not be read.
func occurrences(obj caldav.CalendarObject, calName string, from, to time.Time, loc *time.Location, notes *[]string) []eventView {
	if obj.Data == nil {
		return nil
	}
	var master *ical.Component
	overrides := map[int64]*ical.Component{}
	for _, child := range obj.Data.Children {
		if child.Name != ical.CompEvent {
			continue
		}
		if rp := child.Props.Get(ical.PropRecurrenceID); rp != nil {
			if rid, _, err := propTime(rp, rp.Value, loc); err == nil {
				overrides[rid.Unix()] = child
				continue
			}
		}
		if master == nil {
			master = child
		}
	}

	var out []eventView
	if master != nil {
		out = append(out, expandMaster(obj.Path, calName, master, overrides, from, to, loc, notes)...)
	}
	for rid, ov := range overrides {
		start, end, allDay, err := eventTimes(ov, loc)
		if err != nil {
			*notes = append(*notes, fmt.Sprintf("%s: skipped an instance: %v", obj.Path, err))
			continue
		}
		if !overlaps(start, end, from, to) {
			continue
		}
		v := newView(obj.Path, calName, ov, start, end, allDay, loc)
		v.Recurring = true
		v.RecurrenceID = formatTime(time.Unix(rid, 0), loc)
		out = append(out, v)
	}
	return out
}

// expandMaster returns the occurrences that ev, the main event of a calendar
// object, has in [from, to): its own times, or the ones its recurrence
// generates. Those that overrides replaces, keyed by their original start in
// Unix time, are left out; occurrences adds the replacements.
func expandMaster(id, calName string, ev *ical.Component, overrides map[int64]*ical.Component, from, to time.Time, loc *time.Location, notes *[]string) []eventView {
	start, end, allDay, err := eventTimes(ev, loc)
	if err != nil {
		*notes = append(*notes, fmt.Sprintf("%s: skipped: %v", id, err))
		return nil
	}
	set, err := recurrenceSet(ev, start, loc)
	if err != nil {
		*notes = append(*notes, fmt.Sprintf("%s: recurrence not understood (%v); only its first occurrence is shown", id, err))
	}
	if set == nil {
		if !overlaps(start, end, from, to) {
			return nil
		}
		return []eventView{newView(id, calName, ev, start, end, allDay, loc)}
	}

	// An all-day series keeps its length in days, so an occurrence across a
	// daylight-saving change still ends at midnight.
	days := 0
	if allDay {
		days = int(end.Sub(start).Round(24*time.Hour) / (24 * time.Hour))
	}
	length := end.Sub(start)
	var out []eventView
	next := set.Iterator()
	for n := 0; ; n++ {
		occ, ok := next()
		if !ok || !occ.Before(to) {
			break
		}
		if n >= maxExpansion {
			*notes = append(*notes, fmt.Sprintf("%s: recurs too often to expand in full; occurrences after %s are missing", id, formatTime(occ, loc)))
			break
		}
		occEnd := occ.Add(length)
		if allDay {
			occEnd = occ.AddDate(0, 0, days)
		}
		if !overlaps(occ, occEnd, from, to) {
			continue
		}
		if _, replaced := overrides[occ.Unix()]; replaced {
			continue
		}
		v := newView(id, calName, ev, occ, occEnd, allDay, loc)
		v.Recurring = true
		v.RecurrenceID = formatTime(occ, loc)
		out = append(out, v)
	}
	return out
}

// newView builds the view of one occurrence of ev.
func newView(id, calName string, ev *ical.Component, start, end time.Time, allDay bool, loc *time.Location) eventView {
	text := func(name string) string {
		s, _ := ev.Props.Text(name)
		return s
	}
	status := strings.ToUpper(text(ical.PropStatus))
	v := eventView{
		ID:          id,
		Calendar:    calName,
		UID:         text(ical.PropUID),
		Summary:     text(ical.PropSummary),
		Description: text(ical.PropDescription),
		Location:    text(ical.PropLocation),
		AllDay:      allDay,
		Status:      status,
		start:       start,
		end:         end,
	}
	if allDay {
		v.Start = start.In(loc).Format(dateLayout)
		last := end.AddDate(0, 0, -1)
		if last.Before(start) {
			last = start
		}
		v.End = last.In(loc).Format(dateLayout)
	} else {
		v.Start = formatTime(start, loc)
		v.End = formatTime(end, loc)
	}
	v.busy = blocksTime(ev, allDay, status)
	return v
}

// blocksTime reports whether an event makes its time busy. TRANSP decides
// when present; without it a timed event is busy and an all-day one is not,
// which is how calendar apps create them (birthdays and holidays do not fill
// the day). A cancelled event never is.
func blocksTime(ev *ical.Component, allDay bool, status string) bool {
	if status == string(ical.EventCancelled) {
		return false
	}
	transp, _ := ev.Props.Text(ical.PropTransparency)
	switch strings.ToUpper(transp) {
	case "TRANSPARENT":
		return false
	case "OPAQUE":
		return true
	}
	return !allDay
}

// sortViews orders occurrences by start, then end, then summary.
func sortViews(v []eventView) {
	sort.SliceStable(v, func(i, j int) bool {
		if !v[i].start.Equal(v[j].start) {
			return v[i].start.Before(v[j].start)
		}
		if !v[i].end.Equal(v[j].end) {
			return v[i].end.Before(v[j].end)
		}
		return v[i].Summary < v[j].Summary
	})
}
