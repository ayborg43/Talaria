package cron

import (
	"testing"
	"time"
)

// Around the clock changes a schedule moves forward and runs once at each time: in the hour that repeats when the
// clocks go back it used to come out earlier than the last run, so a job was due again every few seconds.
func TestSchedulesAcrossTheClockChanges(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone data")
	}
	next := func(spec string, after time.Time) time.Time {
		s, err := ParseSchedule(spec)
		if err != nil {
			t.Fatal(err)
		}
		n, ok := s.Next(after)
		if !ok {
			t.Fatalf("%s: no next time", spec)
		}
		if !n.After(after) {
			t.Fatalf("%s after %s gave %s, which is not later", spec, after, n)
		}
		return n
	}
	// 1 November 2026: 02:00 EDT becomes 01:00 EST, so 01:00-01:59 happens twice.
	firstHalfPast := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(ny)  // 01:30 EDT
	secondHalfPast := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC).In(ny) // 01:30 EST
	if got := next("30 1 * * *", firstHalfPast); got.Day() != 2 {
		t.Fatalf("a daily 01:30 ran twice on the night the clocks went back: next %s", got)
	}
	if got := next("*/15 * * * *", secondHalfPast); !got.Equal(time.Date(2026, 11, 1, 6, 45, 0, 0, time.UTC)) {
		t.Fatalf("every 15 minutes, in the repeated hour: %s", got)
	}
	// Walking a whole night every 5 minutes never goes back and never stalls.
	at := time.Date(2026, 10, 31, 23, 0, 0, 0, ny)
	for range 100 {
		n := next("*/5 * * * *", at)
		if n.Sub(at) > 65*time.Minute {
			t.Fatalf("a gap from %s to %s", at, n)
		}
		at = n
	}
	// 8 March 2026: 02:00 EST becomes 03:00 EDT, so 02:30 never happens: the job runs once, just after the jump.
	before := time.Date(2026, 3, 8, 1, 0, 0, 0, ny)
	got := next("30 2 * * *", before)
	if got.Day() != 8 || got.Hour() != 3 {
		t.Fatalf("a skipped 02:30: %s", got)
	}
	if again := next("30 2 * * *", got); again.Day() != 9 {
		t.Fatalf("it ran twice: %s", again)
	}
}
