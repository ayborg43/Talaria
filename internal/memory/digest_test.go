package memory

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func digestNotes(t *testing.T) *Notes {
	t.Helper()
	dir := t.TempDir()
	return &Notes{Dir: dir, Log: OpenLog(filepath.Join(dir, "changes.jsonl"))}
}

func TestTheDigestShowsEveryNoteAndWhatRestsOnNothing(t *testing.T) {
	n := digestNotes(t)
	if err := n.add(User, "Prefers short replies", "s1", evidence{quote: "keep it short", confirmed: true}); err != nil {
		t.Fatal(err)
	}
	if err := n.add(User, "Probably likes tea", "s2", evidence{}); err != nil {
		t.Fatal(err)
	}
	if err := n.Add(Agent, "The build runs with make test", "s3"); err != nil {
		t.Fatal(err)
	}
	n.SetProfile(Profile{Name: "Sam", Tone: "plain"})

	out := n.Digest(time.Now(), 7*24*time.Hour)
	for _, want := range []string{
		"What I know about you (USER.md", "1. Prefers short replies", "learned today",
		"2. Probably likes tea", "unconfirmed: you never said this",
		"My own notes (MEMORY.md", "The build runs with make test",
		"call you Sam", "reply in this tone: plain",
		"1 of the notes about you rest on nothing you said",
		"because you said: \"keep it short\"",
		"memory undo ID",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestTheDigestListsRecentChangesWithIdsAndOnlyWithinTheWindow(t *testing.T) {
	n := digestNotes(t)
	n.Add(User, "Lives in Lisbon", "s1")
	n.Replace(User, "Lisbon", "Lives in Porto", "you")
	n.Remove(User, "Porto", "you")

	changes := n.Changes(0)
	if len(changes) != 3 {
		t.Fatalf("%d changes", len(changes))
	}
	out := n.Digest(time.Now(), 24*time.Hour)
	for _, c := range changes {
		if c.ID == "" || !strings.Contains(out, "["+c.ID+"]") {
			t.Errorf("change %+v has no line with its id:\n%s", c, out)
		}
	}
	for _, want := range []string{"added to what I know about you", "became", "removed from what I know about you", "by you"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// A day later, with a window of one hour, nothing counts as recent.
	if later := n.Digest(time.Now().Add(26*time.Hour), time.Hour); !strings.Contains(later, "Nothing changed in the last day") || strings.Contains(later, "[") {
		t.Errorf("%s", later)
	}
}

func TestAnEmptyDigestSaysSo(t *testing.T) {
	out := digestNotes(t).Digest(time.Now(), 7*24*time.Hour)
	if strings.Count(out, "nothing yet") != 2 || !strings.Contains(out, "Nothing changed in the last 7 days") {
		t.Fatalf("%s", out)
	}
}

func TestADigestWithManyChangesIsBounded(t *testing.T) {
	n := digestNotes(t)
	for i := 0; i < maxDigestChanges+5; i++ {
		n.Log.Record(Change{At: time.Now(), Target: "memory", Action: "add", Text: "note", Source: "s"})
	}
	out := n.Digest(time.Now(), 24*time.Hour)
	if got := strings.Count(out, "added to my notes"); got != maxDigestChanges || !strings.Contains(out, "and 5 more, older") {
		t.Fatalf("%d lines:\n%s", got, out)
	}
}

func TestSimilarNotesAreFoundButNothingIsChanged(t *testing.T) {
	n := digestNotes(t)
	n.Add(User, "Lives in Lagos", "s1")
	n.Add(User, "Prefers short replies", "s1")
	n.Add(User, "Works as a nurse", "s1")

	got := n.Similar(User, "Lives in Abuja")
	if len(got) != 1 || got[0].Text != "Lives in Lagos" {
		t.Fatalf("%+v", got)
	}
	if len(n.Similar(User, "Allergic to penicillin")) != 0 || len(n.Similar(User, "Lives in Lagos")) != 0 || len(n.Similar(User, "Tea")) != 0 {
		t.Fatal("an unrelated note, the same note and a single word are not similar")
	}
	if entries, _, _, _ := n.Entries(User); len(entries) != 3 {
		t.Fatalf("the hint changed the notes: %+v", entries)
	}
}
