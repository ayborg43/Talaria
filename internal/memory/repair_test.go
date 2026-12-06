package memory

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var repairNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.Local)

func daysAgo(n int) string { return repairNow.AddDate(0, 0, -n).Format("2006-01-02") }

func repairNotes(t *testing.T, target Target, entries ...Entry) *Notes {
	t.Helper()
	dir := t.TempDir()
	n := &Notes{Dir: dir, Log: OpenLog(dir + "/log.jsonl")}
	if err := n.save(target, entries); err != nil {
		t.Fatal(err)
	}
	return n
}

func texts(n *Notes, t Target) []string {
	es, _ := n.load(t)
	var out []string
	for _, e := range es {
		out = append(out, e.Text)
	}
	return out
}

func TestRepairLetsGoDuplicatesAndKeepsTheStrongerOne(t *testing.T) {
	n := repairNotes(t, User,
		Entry{Date: daysAgo(5), Text: "Likes terse answers."},                    // older, confirmed
		Entry{Date: daysAgo(2), Text: "likes  TERSE answers", Unconfirmed: true}, // newer but unconfirmed
		Entry{Date: daysAgo(9), Text: "Lives in Abuja", Unconfirmed: true},       // older
		Entry{Date: daysAgo(1), Text: "lives in abuja!", Unconfirmed: true},      // newer: this one stays
		Entry{Date: daysAgo(3), Text: "Café au lait is the usual"},               // not a duplicate of anything
		Entry{Date: daysAgo(3), Text: "Prefers the 3pm slot, not the 4pm one"},   // different words
	)
	rep, err := n.Repair(repairNow)
	if err != nil || rep.Duplicates != 2 || rep.Stale != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	got := strings.Join(texts(n, User), " | ")
	for _, want := range []string{"Likes terse answers.", "lives in abuja!", "Café au lait", "Prefers the 3pm"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q should have stayed: %s", want, got)
		}
	}
	for _, gone := range []string{"TERSE answers", "Lives in Abuja"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q should have been let go: %s", gone, got)
		}
	}
}

func TestRepairLetsGoOnlyUnconfirmedNotesThatAreOldAndNotRepeated(t *testing.T) {
	n := repairNotes(t, Agent,
		Entry{Date: daysAgo(61), Text: "the build is slow on CI", Unconfirmed: true},   // let go
		Entry{Date: daysAgo(59), Text: "the cache lives in /tmp/x", Unconfirmed: true}, // young enough
		Entry{Date: daysAgo(400), Text: "tests run with go test ./..."},                // confirmed: age is no reason
		Entry{Text: "an old hand-written note", Unconfirmed: true},                     // no date: never let go for age
	)
	rep, err := n.Repair(repairNow)
	if err != nil || rep.Stale != 1 || rep.Duplicates != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if got := strings.Join(texts(n, Agent), " | "); strings.Contains(got, "build is slow") || !strings.Contains(got, "cache lives") ||
		!strings.Contains(got, "go test") || !strings.Contains(got, "hand-written") {
		t.Fatalf("%s", got)
	}
}

func TestLettingGoIsRecordedWithAReasonAndCanBeUndone(t *testing.T) {
	n := repairNotes(t, Agent, Entry{Date: daysAgo(90), Text: "the build is slow on CI", Unconfirmed: true})
	if _, err := n.Repair(repairNow); err != nil {
		t.Fatal(err)
	}
	ch := n.Changes(5)
	if len(ch) != 1 || ch[0].Action != "archive" || ch[0].Before != "the build is slow on CI" || ch[0].Source != "repair" ||
		!strings.Contains(ch[0].Why, "never confirmed") || ch[0].Target != "memory" {
		t.Fatalf("%+v", ch)
	}
	if len(texts(n, Agent)) != 0 {
		t.Fatal("it should be gone from the notes")
	}
	if err := n.Undo(ch[0].ID); err != nil {
		t.Fatal(err)
	}
	es, _ := n.load(Agent)
	if len(es) != 1 || es[0].Text != "the build is slow on CI" || es[0].Unconfirmed || es[0].Date != today() {
		t.Fatalf("put back as the person's own, dated today: %+v", es)
	}
	if err := n.Undo(ch[0].ID); err == nil {
		t.Fatal("a note already back cannot be put back twice")
	}
}

func TestRepairDoesNothingToTidyNotes(t *testing.T) {
	n := repairNotes(t, User, Entry{Date: daysAgo(1), Text: "likes tea"}, Entry{Date: daysAgo(1), Text: "lives in Abuja"})
	rep, err := n.Repair(repairNow)
	if err != nil || rep.Total() != 0 || len(n.Changes(5)) != 0 || len(texts(n, User)) != 2 {
		t.Fatalf("%+v %v %v", rep, err, n.Changes(5))
	}
	if rep, err := (&Notes{Dir: t.TempDir()}).Repair(repairNow); err != nil || rep.Total() != 0 {
		t.Fatalf("no notes yet: %+v %v", rep, err)
	}
}

// Saying an unconfirmed note again counts as repeating it, so it starts its 60 days over.
func TestRepeatingAnUnconfirmedNoteKeepsItAlive(t *testing.T) {
	n := repairNotes(t, Agent, Entry{Date: daysAgo(90), Source: "s1", Text: "the build is slow on CI", Unconfirmed: true})
	if err := n.add(Agent, "The build is slow on CI", "s2", evidence{}); err != nil {
		t.Fatal(err)
	}
	es, _ := n.load(Agent)
	if len(es) != 1 || es[0].Date != today() || !es[0].Unconfirmed || es[0].Source != "s1" {
		t.Fatalf("%+v", es)
	}
	if rep, _ := n.Repair(time.Now()); rep.Total() != 0 {
		t.Fatalf("it was just said again: %+v", rep)
	}
}

// The repair runs by itself while the agent and the person write notes: nothing written meanwhile is lost.
func TestRepairAndWritersDoNotLoseEachOthersNotes(t *testing.T) {
	n := repairNotes(t, Agent)
	n.Dir = t.TempDir()
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := n.Add(Agent, fmt.Sprintf("note number %d about something", i), "you"); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := n.Repair(repairNow); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := len(texts(n, Agent)); got != 12 {
		t.Fatalf("%d of 12 notes survived", got)
	}
}
