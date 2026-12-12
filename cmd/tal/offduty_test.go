package main

import (
	"testing"
	"time"

	"talaria/internal/persona"
)

// A staff member off for the day is said to be, with when it next starts; one at work is not held.
func TestOffDutySaysWhenAStaffMemberStarts(t *testing.T) {
	zone := time.FixedZone("WAT", 3600)
	nine := persona.Hours{Start: "09:00", End: "17:00", Weekends: true}
	weekdays := persona.Hours{Start: "09:00", End: "17:00"}
	kai := persona.Agent{Name: "Kai"}
	sat := time.Date(2026, 12, 12, 5, 10, 0, 0, zone) // a Saturday, before nine
	cases := []struct {
		a    persona.Agent
		h    persona.Hours
		now  time.Time
		want string
	}{
		{kai, nine, sat, "Kai works 09:00–17:00, every day, so it starts at 09:00"},
		{kai, nine, sat.Add(13 * time.Hour), "Kai works 09:00–17:00, every day, so it starts tomorrow at 09:00"},
		{kai, weekdays, sat, "Kai works 09:00–17:00, weekdays, so it starts on Monday at 09:00"},
		{kai, nine, sat.Add(5 * time.Hour), ""},
		{persona.Agent{Name: "Kai", Paused: true}, nine, sat.Add(5 * time.Hour), "Kai is paused; its cards start when you resume it"},
	}
	for _, c := range cases {
		if got := offDuty(c.a, c.h, c.now); got != c.want {
			t.Errorf("at %s: got %q, want %q", c.now.Format("Mon 15:04"), got, c.want)
		}
	}
}
