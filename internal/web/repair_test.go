package web

import (
	"strings"
	"testing"
	"time"

	"talaria/internal/memory"
)

// The server's own hourly tidy lets go of a duplicate and says so in the log and the change list, and does nothing
// when there are no notes.
func TestTheHourlyTidyLetsGoDuplicates(t *testing.T) {
	dir := t.TempDir()
	notes := &memory.Notes{Dir: dir, Log: memory.OpenLog(dir + "/changes.jsonl")}
	for _, text := range []string{"likes terse answers", "Likes terse answers!"} { // the same note, worded alike
		if err := notes.Add(memory.User, text, "you"); err != nil {
			t.Fatal(err)
		}
	}
	var logged []string
	s := &Server{Notes: notes, Logf: func(f string, a ...any) { logged = append(logged, f) }}
	s.repairNotes(time.Now())
	es, _, _, _ := notes.Entries(memory.User)
	if len(es) != 1 {
		t.Fatalf("the duplicates should be down to one: %+v", es)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "tidied the notes") {
		t.Fatalf("log %q", logged)
	}
	if ch := notes.Changes(5); len(ch) == 0 || ch[0].Action != "archive" {
		t.Fatalf("%+v", ch)
	}
	(&Server{}).repairNotes(time.Now()) // no notes set up: nothing happens, and nothing panics
}
