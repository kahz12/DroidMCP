package main

import (
	"testing"
	"time"
)

func TestParseCronRejects(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * *", "@reboot",
		"60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 13 *", "* * * * 8",
		"5-1 * * * *", "*/0 * * * *", "*/x * * * *", "a * * * *", "1,,2 * * * *", "* * * foo *",
	} {
		if _, err := parseCron(expr); err == nil {
			t.Errorf("parseCron(%q) accepted", expr)
		}
	}
}

func TestCronNext(t *testing.T) {
	at := func(y int, mo time.Month, d, h, mi int) time.Time { return time.Date(y, mo, d, h, mi, 0, 0, time.UTC) }
	base := time.Date(2026, 10, 6, 10, 30, 15, 0, time.UTC) // a Tuesday
	cases := []struct {
		expr string
		want time.Time
	}{
		{"* * * * *", at(2026, 10, 6, 10, 31)},
		{"*/15 * * * *", at(2026, 10, 6, 10, 45)},
		{"0 * * * *", at(2026, 10, 6, 11, 0)},
		{"30 10 * * *", at(2026, 10, 7, 10, 30)}, // strictly after base
		{"0 8 * * mon-fri", at(2026, 10, 7, 8, 0)},
		{"0 8 * * sat,sun", at(2026, 10, 10, 8, 0)},
		{"0 0 * * 7", at(2026, 10, 11, 0, 0)}, // 7 is Sunday
		{"0 0 1 * *", at(2026, 11, 1, 0, 0)},
		{"0 0 29 2 *", at(2028, 2, 29, 0, 0)},
		{"15 14 1 jan *", at(2027, 1, 1, 14, 15)},
		{"0 0 */10 * *", at(2026, 10, 11, 0, 0)}, // 1, 11, 21, 31
		// Both day fields restricted: either one matching is enough (Friday 9th).
		{"0 0 13 * 5", at(2026, 10, 9, 0, 0)},
		{"10-20/5 9 * * *", at(2026, 10, 7, 9, 10)},
		{"@hourly", at(2026, 10, 6, 11, 0)},
		{"@daily", at(2026, 10, 7, 0, 0)},
		{"@weekly", at(2026, 10, 11, 0, 0)},
		{"@monthly", at(2026, 11, 1, 0, 0)},
		{"@yearly", at(2027, 1, 1, 0, 0)},
	}
	for _, tc := range cases {
		spec, err := parseCron(tc.expr)
		if err != nil {
			t.Errorf("parseCron(%q): %v", tc.expr, err)
			continue
		}
		if got := spec.next(base, time.UTC); !got.Equal(tc.want) {
			t.Errorf("%q: next = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestCronNextNeverFires(t *testing.T) {
	spec, err := parseCron("0 0 30 2 *")
	if err != nil {
		t.Fatal(err)
	}
	if got := spec.next(time.Now(), time.UTC); !got.IsZero() {
		t.Fatalf("30 February fired at %v", got)
	}
}

func TestCronNextUsesTimeZone(t *testing.T) {
	bogota, err := time.LoadLocation("America/Bogota") // UTC-5, no DST
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := parseCron("0 8 * * *")
	got := spec.next(time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC), bogota) // 07:00 in Bogotá
	if want := time.Date(2026, 10, 6, 13, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("08:00 Bogotá = %v, want %v", got, want)
	}
}

// Across daylight-saving changes a daily job fires once a day: a wall time
// that does not exist is skipped, and one that happens twice fires once.
func TestCronNextAcrossDaylightSaving(t *testing.T) {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := parseCron("30 2 * * *")

	// 2026-03-29 jumps from 02:00 to 03:00: there is no 02:30 that day.
	got := spec.next(time.Date(2026, 3, 28, 12, 0, 0, 0, madrid), madrid)
	if want := time.Date(2026, 3, 30, 2, 30, 0, 0, madrid); !got.Equal(want) {
		t.Errorf("spring forward: next = %v, want %v", got, want)
	}

	// 2026-10-25 repeats 02:00-03:00: 02:30 happens twice but fires once.
	first := spec.next(time.Date(2026, 10, 24, 12, 0, 0, 0, madrid), madrid)
	if first.Day() != 25 || first.Hour() != 2 || first.Minute() != 30 {
		t.Fatalf("fall back: first = %v, want 02:30 on the 25th", first)
	}
	second := spec.next(first, madrid)
	if want := time.Date(2026, 10, 26, 2, 30, 0, 0, madrid); !second.Equal(want) {
		t.Errorf("fall back: next after %v = %v, want %v", first, second, want)
	}
}

// nextWithin fails the test if next does not return: a step that stays on the
// same time would otherwise hold the test until go test's own timeout.
func nextWithin(t *testing.T, spec *cronSpec, from time.Time, loc *time.Location) time.Time {
	t.Helper()
	done := make(chan time.Time, 1)
	go func() { done <- spec.next(from, loc) }()
	select {
	case got := <-done:
		return got
	case <-time.After(10 * time.Second):
		t.Fatalf("next(%v) in %v does not end", from, loc)
		return time.Time{}
	}
}

// Around every clock change, in zones on both sides of UTC, next ends and
// returns the first matching minute. The zones cover changes at 02:00, at
// midnight (Santiago, Havana, Cairo), at 01:00 UTC, and one of half an hour
// (Lord Howe). The year is a past one so that new time zone rules cannot alter
// it.
func TestCronNextAroundClockChanges(t *testing.T) {
	exprs := []string{"* * * * *", "*/7 * * * *", "0,30,59 * * * *", "30 2 * * *", "0 0 * * *", "0 8 * * *", "0 0 1 * *", "15 1 * * sun"}
	for _, zone := range []string{
		"America/New_York", "America/Santiago", "America/Havana", "Atlantic/Azores",
		"Europe/Madrid", "Africa/Cairo", "Australia/Lord_Howe",
	} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		offset := func(at time.Time) int { _, o := at.In(loc).Zone(); return o }
		changes := 0
		end := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		for hour := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC); hour.Before(end); hour = hour.Add(time.Hour) {
			before, after := offset(hour.Add(-time.Hour)), offset(hour)
			if before == after {
				continue
			}
			changes++
			for _, expr := range exprs {
				spec, err := parseCron(expr)
				if err != nil {
					t.Fatal(err)
				}
				for from := hour.Add(-3 * time.Hour); from.Before(hour.Add(2 * time.Hour)); from = from.Add(13 * time.Minute) {
					got := nextWithin(t, spec, from, loc)
					if !got.After(from) {
						t.Fatalf("%s %q: next(%v) = %v, not later", zone, expr, from.In(loc), got)
					}
					// Going back repeats wall times, which fire once by design, so
					// only the change forward has a single right answer.
					if after < before {
						continue
					}
					if want := firstMatch(spec, from, loc); !got.Equal(want) {
						t.Errorf("%s %q: next(%v) = %v, want %v", zone, expr, from.In(loc), got, want)
					}
				}
			}
		}
		if changes != 2 {
			t.Errorf("%s: %d clock changes seen, want 2", zone, changes)
		}
	}
}

// firstMatch walks forward one minute at a time in absolute time.
func firstMatch(c *cronSpec, from time.Time, loc *time.Location) time.Time {
	at := from.In(loc).Truncate(time.Minute)
	for {
		at = at.Add(time.Minute)
		if c.month&(1<<uint(at.Month())) != 0 && c.dayMatches(at) &&
			c.hour&(1<<uint(at.Hour())) != 0 && c.minute&(1<<uint(at.Minute())) != 0 {
			return at
		}
	}
}

func TestParseScheduleRequiresExactlyOne(t *testing.T) {
	if _, err := parseSchedule("", 0, time.UTC); err == nil {
		t.Error("accepted no schedule")
	}
	if _, err := parseSchedule("* * * * *", time.Hour, time.UTC); err == nil {
		t.Error("accepted cron and interval together")
	}
	for _, every := range []time.Duration{30 * time.Second, maxInterval + time.Second} {
		if _, err := parseSchedule("", every, time.UTC); err == nil {
			t.Errorf("accepted interval %v", every)
		}
	}
}

// Interval tasks stay on prev + k*every: a late tick or a restart does not
// shift them, and missed slots are skipped rather than run in a burst.
func TestIntervalNextKeepsPhase(t *testing.T) {
	s, err := parseSchedule("", time.Hour, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	prev := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)
	for now, want := range map[time.Time]time.Time{
		prev:                        prev.Add(time.Hour),
		prev.Add(time.Second):       prev.Add(time.Hour),
		prev.Add(150 * time.Minute): prev.Add(3 * time.Hour),
	} {
		if got := s.next(now, prev); !got.Equal(want) {
			t.Errorf("next(%v) = %v, want %v", now, got, want)
		}
	}
	if got := s.next(prev, time.Time{}); !got.Equal(prev.Add(time.Hour)) {
		t.Errorf("first run = %v, want one interval after now", got)
	}
}

// A monotonic reading in a fire time would make time.Now().After compare
// monotonic clocks, which do not advance while the phone is suspended.
func TestNextHasNoMonotonicReading(t *testing.T) {
	every, err := parseSchedule("", time.Hour, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	cron, err := parseSchedule("0 * * * *", 0, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	first := every.next(now, time.Time{})
	for name, got := range map[string]time.Time{
		"interval": first, "interval, later": every.next(first.Add(time.Minute), first), "cron": cron.next(now, time.Time{}),
	} {
		if got != got.Round(0) {
			t.Errorf("%s: %v has a monotonic reading", name, got)
		}
	}
}
