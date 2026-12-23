package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// isSeries reports whether an event recurs.
func isSeries(ev *ical.Component) bool {
	return ev.Props.Get(ical.PropRecurrenceRule) != nil || ev.Props.Get(ical.PropRecurrenceDates) != nil
}

// ruleUntil returns the UNTIL value of an RRULE and its position in it.
func ruleUntil(rule string) (value string, at int, ok bool) {
	for part := range strings.SplitSeq(rule, ";") {
		if name, v, found := strings.Cut(part, "="); found && strings.EqualFold(strings.TrimSpace(name), "UNTIL") {
			return v, at + len(name) + 1, true
		}
		at += len(part) + 1
	}
	return "", 0, false
}

// untilTime reads an UNTIL value for a series whose DTSTART is in zone. A
// date includes that whole day, and a date-time without a zone is in the
// series' own, as DTSTART is.
func untilTime(value string, zone *time.Location) (time.Time, error) {
	switch {
	case len(value) == len(icalDate):
		day, err := time.ParseInLocation(icalDate, value, zone)
		return day.AddDate(0, 0, 1).Add(-time.Second), err
	case strings.HasSuffix(value, "Z"):
		return time.Parse(icalDateTimeUTC, value)
	}
	return time.ParseInLocation(icalDateTime, value, zone)
}

// clock is the wall-clock time every generated occurrence of a series has in
// the series' zone.
type clock struct {
	hour, min, sec int
	zone           *time.Location
}

func clockOf(t time.Time, zone *time.Location) clock {
	h, m, s := t.In(zone).Clock()
	return clock{h, m, s, zone}
}

// on returns the clock's time on t's day.
func (c clock) on(t time.Time) time.Time {
	y, m, d := t.In(c.zone).Date()
	return time.Date(y, m, d, c.hour, c.min, c.sec, 0, c.zone)
}

// sameDay reports whether a and b fall on the same date in loc.
func sameDay(a, b time.Time, loc *time.Location) bool {
	return a.In(loc).Format(icalDate) == b.In(loc).Format(icalDate)
}

// occurrenceWhere returns the first occurrence of a series that match
// accepts, DTSTART included. Occurrences are read up to a day after near.
func occurrenceWhere(set *rrule.Set, start, near time.Time, match func(time.Time) bool) (time.Time, bool) {
	if match(start) {
		return start, true
	}
	next := set.Iterator()
	for range maxExpansion {
		occ, ok := next()
		if !ok || occ.After(near.AddDate(0, 0, 1)) {
			break
		}
		if match(occ) {
			return occ, true
		}
	}
	return time.Time{}, false
}

// retimeSeries applies a time change to a whole series. list_events gives
// every occurrence the same id, so start and end name the times of one
// occurrence, the one on that day: the series takes its time of day and its
// length, and keeps its days. EXDATE, RDATE, RECURRENCE-ID and UNTIL point at
// occurrences by their start, so they move along with it.
func retimeSeries(cal *ical.Calendar, ev *ical.Component, ch timeChange, loc *time.Location) error {
	start, end, allDay, err := eventTimes(ev, loc)
	if err != nil {
		return err
	}
	set, err := recurrenceSet(ev, start, loc)
	if err != nil {
		return fmt.Errorf("the times of this series cannot be changed, its recurrence is not understood: %w", err)
	}
	if ch.start != nil && ch.start.date != allDay || ch.end != nil && ch.end.date != allDay {
		if allDay {
			return errors.New("this is an all-day series: give start and end as dates")
		}
		return errors.New("this is a timed series: give start and end with a time, not as dates")
	}
	zone := start.Location()
	oldClock := clockOf(start, zone)
	newClock := oldClock
	oldLength := lengthOf(start, end, allDay)

	// from is the occurrence the change describes, with its new start.
	from := start
	switch {
	case ch.start != nil:
		occ, ok := occurrenceWhere(set, start, ch.start.t, func(t time.Time) bool { return sameDay(t, ch.start.t, loc) })
		if !ok {
			return fmt.Errorf("the series has no occurrence on %s: give start on the day of one of its occurrences to change the time of day of the whole series (its days cannot be changed here)", ch.start.t.In(loc).Format(dateLayout))
		}
		if !sameDay(occ, ch.start.t, zone) {
			return fmt.Errorf("the new start falls on another day in the time zone of the series (%s), and its days cannot be changed here", zone)
		}
		from, newClock = ch.start.t, clockOf(ch.start.t, zone)
	case ch.end != nil:
		// The occurrence that starts on the day of end and before it. Failing
		// that, the one whose current length takes it into that day: an event
		// that runs past midnight starts the day before it ends.
		day := ch.end.t
		occ, ok := occurrenceWhere(set, start, day, func(t time.Time) bool {
			return sameDay(t, day, loc) && (allDay || t.Before(day))
		})
		if !ok {
			occ, ok = occurrenceWhere(set, start, day, func(t time.Time) bool {
				e := oldLength.after(t)
				if allDay {
					e = e.AddDate(0, 0, -1)
				}
				return sameDay(e, day, loc)
			})
		}
		if !ok {
			return fmt.Errorf("no occurrence of the series starts or ends on %s: give start too, or duration_minutes", day.In(loc).Format(dateLayout))
		}
		from = occ
	}
	newLength := oldLength
	if ch.end != nil || ch.minutes > 0 {
		to, err := ch.newEnd(from, allDay)
		if err != nil {
			return err
		}
		newLength = lengthOf(from, to, allDay)
	}

	if newClock != oldClock {
		if err := moveClock(ev, oldClock, newClock); err != nil {
			return err
		}
	}
	setSpan(ev, newClock.on(start), newLength)
	for _, child := range cal.Children {
		rp := child.Props.Get(ical.PropRecurrenceID)
		if child.Name != ical.CompEvent || rp == nil {
			continue
		}
		slot, date, err := propTime(rp, rp.Value, loc)
		if err != nil || date != allDay {
			continue
		}
		moved := slot
		if slot.Equal(oldClock.on(slot)) {
			moved = newClock.on(slot)
			rp.Value = sameForm(rp.Value, slot, moved)
		}
		// An instance moved to another time stays there. One that only lasts
		// longer or shorter than the series moves with it and keeps its length.
		s, e, day, err := eventTimes(child, loc)
		if err != nil || day != allDay || !s.Equal(slot) {
			continue
		}
		length := lengthOf(s, e, day)
		if length == oldLength {
			length = newLength
		}
		setSpan(child, moved.In(s.Location()), length)
	}
	return nil
}

// moveClock moves what the properties of a series say about its occurrences
// from one time of day to another.
func moveClock(ev *ical.Component, from, to clock) error {
	opt, err := ev.Props.RecurrenceRule()
	if err != nil {
		return err
	}
	if opt != nil && (opt.Freq > rrule.DAILY || len(opt.Byhour)+len(opt.Byminute)+len(opt.Bysecond) > 0) {
		return errors.New("the rule of this series sets its hours, so its start time cannot be changed here")
	}
	for _, name := range []string{ical.PropRecurrenceDates, ical.PropExceptionDates} {
		props := ev.Props[name]
		for i := range props {
			if props[i].ValueType() == ical.ValuePeriod {
				return errors.New("this series lists occurrences as periods (RDATE), so its start time cannot be changed here")
			}
			values := strings.Split(props[i].Value, ",")
			for j, v := range values {
				// Values at the series' own time of day move with it. Dates and
				// other times are left as they are.
				if t, date, err := propTime(&props[i], v, from.zone); err == nil && !date && t.Equal(from.on(t)) {
					values[j] = sameForm(v, t, to.on(t))
				}
			}
			props[i].Value = strings.Join(values, ",")
		}
	}
	rule := ev.Props.Get(ical.PropRecurrenceRule)
	if rule == nil {
		return nil
	}
	value, at, ok := ruleUntil(rule.Value)
	if !ok || len(value) == len(icalDate) {
		return nil
	}
	until, err := untilTime(value, from.zone)
	if err != nil {
		return err
	}
	// The last day that has an occurrence stays the last one.
	last := until
	if until.Before(from.on(until)) {
		last = until.In(from.zone).AddDate(0, 0, -1)
	}
	if until.Before(to.on(last)) || !until.Before(to.on(last.In(from.zone).AddDate(0, 0, 1))) {
		rule.Value = rule.Value[:at] + sameForm(value, until, to.on(last)) + rule.Value[at+len(value):]
	}
	return nil
}

// sameForm writes t as old, the property value that was read as was, is
// written: in UTC with a Z, or as a local time in the same zone.
func sameForm(old string, was, t time.Time) string {
	if strings.HasSuffix(old, "Z") {
		return t.UTC().Format(icalDateTimeUTC)
	}
	return t.In(was.Location()).Format(icalDateTime)
}

// span is how long an event lasts: whole days, or a duration.
type span struct {
	days int
	d    time.Duration
}

// lengthOf returns the span from start to end. The days of an all-day event are
// rounded because the day of a daylight-saving change lasts 23 or 25 hours.
func lengthOf(start, end time.Time, allDay bool) span {
	if allDay {
		return span{days: max(1, int(end.Sub(start).Round(24*time.Hour)/(24*time.Hour)))}
	}
	return span{d: end.Sub(start)}
}

// after returns the end of an event of this length that starts at t.
func (s span) after(t time.Time) time.Time {
	return t.AddDate(0, 0, s.days).Add(s.d)
}

// setSpan writes the DTSTART and DTEND (dropping any DURATION) of an event of
// a series, in the form its DTSTART has: a series follows the wall clock of
// its zone, which a change to UTC would lose. start must be in that zone.
func setSpan(ev *ical.Component, start time.Time, length span) {
	sp := ev.Props.Get(ical.PropDateTimeStart)
	end := ical.NewProp(ical.PropDateTimeEnd)
	for name, values := range sp.Params {
		end.Params[name] = values
	}
	if length.days > 0 {
		sp.Value, end.Value = start.Format(icalDate), length.after(start).Format(icalDate)
	} else {
		sp.Value, end.Value = sameForm(sp.Value, start, start), sameForm(sp.Value, start, length.after(start))
	}
	ev.Props.Del(ical.PropDuration)
	ev.Props.Set(end)
}
