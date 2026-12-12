package persona

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Hours are when someone works: a start and an end time on the same day ("09:00" to "17:00", on the server's clock),
// and whether Saturdays and Sundays are working days. A project has them, and one of its staff may have its own.
type Hours struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Weekends bool   `json:"weekends"`
}

// DefaultHours are a project's hours until they are set: nine to five, weekends included.
var DefaultHours = Hours{Start: "09:00", End: "17:00", Weekends: true}

func clock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a time like 09:00", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// Check says what is wrong with them.
func (h Hours) Check() (Hours, error) {
	h.Start, h.End = strings.TrimSpace(h.Start), strings.TrimSpace(h.End)
	a, err := clock(h.Start)
	if err != nil {
		return h, err
	}
	b, err := clock(h.End)
	if err != nil {
		return h, err
	}
	if b <= a {
		return h, errors.New("the day must end after it starts, on the same day")
	}
	if b-a < 60 {
		return h, errors.New("a working day is at least an hour")
	}
	return h, nil
}

// Day is the start and end of the working day that falls on t's date, and whether t's date is a working day.
func (h Hours) Day(t time.Time) (start, end time.Time, working bool) {
	a, err1 := clock(h.Start)
	b, err2 := clock(h.End)
	if err1 != nil || err2 != nil {
		return time.Time{}, time.Time{}, false
	}
	y, m, d := t.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, t.Location())
	start, end = midnight.Add(time.Duration(a)*time.Minute), midnight.Add(time.Duration(b)*time.Minute)
	wd := t.Weekday()
	return start, end, h.Weekends || (wd != time.Saturday && wd != time.Sunday)
}

// Within says whether t is inside working hours.
func (h Hours) Within(t time.Time) bool {
	start, end, working := h.Day(t)
	return working && !t.Before(start) && t.Before(end)
}

// Next is when the next working day after t starts: today's start, if it is still to come. Hours that never start
// give the zero time.
func (h Hours) Next(t time.Time) time.Time {
	for i := 0; i <= 7; i++ {
		y, m, d := t.Date()
		start, _, working := h.Day(time.Date(y, m, d+i, 12, 0, 0, 0, t.Location()))
		if working && start.After(t) {
			return start
		}
	}
	return time.Time{}
}

// String is how they read: "09:00–17:00, every day" or "…, weekdays".
func (h Hours) String() string {
	days := "every day"
	if !h.Weekends {
		days = "weekdays"
	}
	return h.Start + "–" + h.End + ", " + days
}
