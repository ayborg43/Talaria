package memory

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestImportTakesAListAsTheirOwnNotes(t *testing.T) {
	n := digestNotes(t)
	n.Add(User, "Works as a nurse", "s1")
	paste := `# What I know about you

- Lives in Lisbon
* Has two cats, Mo and Pip
• Prefers short replies
1. Allergic to penicillin
2) Works as a NURSE
> Drinks tea, not coffee

Hobbies:
ok
---
` + strings.Repeat("a very long line ", 30)
	res, err := n.Import(User, paste, "import")
	if err != nil {
		t.Fatal(err)
	}
	want := Imported{Added: 5, Duplicate: 1, TooLong: 1, Skipped: 4}
	if res != want {
		t.Fatalf("got %+v, want %+v", res, want)
	}
	entries, _, _, _ := n.Entries(User)
	var texts []string
	for _, e := range entries {
		texts = append(texts, e.Text)
		if e.Unconfirmed {
			t.Errorf("a note the person pasted is theirs, not an inference: %+v", e)
		}
	}
	for _, w := range []string{"Lives in Lisbon", "Has two cats, Mo and Pip", "Prefers short replies", "Allergic to penicillin", "Drinks tea, not coffee"} {
		if !contains(texts, w) {
			t.Errorf("%q missing from %v", w, texts)
		}
	}
	if changes := n.Changes(0); len(changes) != 6 || changes[0].Source != "import" || changes[0].ID == "" {
		t.Errorf("each note is recorded, so it can be undone: %d %+v", len(changes), changes[0])
	}
	// Every pasted note can be taken back out.
	if err := n.Undo(n.Changes(1)[0].ID); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestImportStopsWhenTheNotesAreFullAndSaysHowManyDidNotFit(t *testing.T) {
	n := digestNotes(t)
	var b strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "- note number %d with some words to take up room\n", i)
	}
	res, err := n.Import(User, b.String(), "import")
	if err != nil {
		t.Fatal(err)
	}
	if res.Added == 0 || res.NoRoom == 0 || res.Added+res.NoRoom != 60 {
		t.Fatalf("%+v", res)
	}
	if raw, _ := os.ReadFile(n.logPath(User)); len(raw) > caps[User] {
		t.Fatalf("the file is %d bytes, over %d", len(raw), caps[User])
	}
	// Once full, a line that is already there is still a duplicate, not "no room".
	if again, _ := n.Import(User, "- note number 0 with some words to take up room", "import"); again.Duplicate != 1 || again.NoRoom != 0 {
		t.Fatalf("%+v", again)
	}
}

func TestImportReadsOnlyTheFirstLinesOfAHugePaste(t *testing.T) {
	n := digestNotes(t)
	res, _ := n.Import(Agent, strings.Repeat("\n", maxImportLines+7), "import")
	if res.Unread != 8 { // the text ends with a line after the last newline
		t.Fatalf("%+v", res)
	}
	if _, err := n.Import(Target("nope"), "x", "import"); err == nil {
		t.Fatal("an unknown target")
	}
}

func TestAFullWriteMatchesErrFull(t *testing.T) {
	n := digestNotes(t)
	err := n.Add(User, strings.Repeat("x", 2000), "s")
	if !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "over the") {
		t.Fatalf("%v", err)
	}
}
