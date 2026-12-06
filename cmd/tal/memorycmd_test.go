package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talaria/internal/memory"
)

func TestTheMemoryCommandShowsAndUndoes(t *testing.T) {
	n := openNotes(t.TempDir())
	if err := n.Add(memory.User, "Lives in Lisbon", "s1"); err != nil {
		t.Fatal(err)
	}
	out := memoryCommand(n, nil, time.Now())
	if !strings.Contains(out, "Lives in Lisbon") || !strings.Contains(out, "memory undo ID") {
		t.Fatalf("%s", out)
	}
	id := n.Changes(1)[0].ID
	if got := memoryCommand(n, []string{"undo", id}, time.Now()); !strings.Contains(got, "Put back") {
		t.Fatalf("%s", got)
	}
	if entries, _, _, _ := n.Entries(memory.User); len(entries) != 0 {
		t.Fatalf("the undo did not take the note out again: %+v", entries)
	}
	if got := memoryCommand(n, []string{"undo", "nope"}, time.Now()); !strings.HasPrefix(got, "Not undone") {
		t.Fatalf("%s", got)
	}
	for _, bad := range [][]string{{"0"}, {"91"}, {"week"}, {"undo"}, {"3", "4"}} {
		if got := memoryCommand(n, bad, time.Now()); !strings.HasPrefix(got, "usage: memory") {
			t.Errorf("%v: %s", bad, got)
		}
	}
	if got := memoryCommand(n, []string{"30"}, time.Now()); !strings.Contains(got, "last 30 days") {
		t.Errorf("%s", got)
	}
}

func TestMemoryImportReadsAFileOrPipedTextAndRefusesABareCommand(t *testing.T) {
	n := openNotes(t.TempDir())
	var out strings.Builder
	if err := runMemoryImport(n, nil, strings.NewReader("- Likes hiking\n- Has a dog\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Added 2 to what I know about you") || !strings.Contains(out.String(), "memory undo ID") {
		t.Fatalf("%s", out.String())
	}

	file := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(file, []byte("- Likes hiking\n- Reads on trains\n"), 0o600)
	out.Reset()
	if err := runMemoryImport(n, []string{"-agent", file}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Added 2 to my own notes") {
		t.Fatalf("-agent goes to the agent's notes: %s", out.String())
	}
	if entries, _, _, _ := n.Entries(memory.User); len(entries) != 2 {
		t.Fatalf("%+v", entries)
	}

	// Nothing piped in and no file: it must not wait on a keyboard.
	if err := runMemoryImport(n, nil, nil, &out); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("%v", err)
	}
	if err := runMemoryImport(n, []string{filepath.Join(t.TempDir(), "missing")}, nil, &out); err == nil {
		t.Fatal("a file that is not there")
	}
	if err := runMemoryImport(n, []string{"a", "b"}, nil, &out); err == nil {
		t.Fatal("two files")
	}
	big := strings.NewReader(strings.Repeat("x\n", maxImportBytes))
	if err := runMemoryImport(n, nil, big, &out); err == nil || !strings.Contains(err.Error(), "in parts") {
		t.Fatalf("%v", err)
	}
	// In a chat the pasted text cannot be told from a command, so it points at the CLI.
	if got := memoryCommand(n, []string{"import"}, time.Now()); !strings.Contains(got, "tal memory import") {
		t.Fatal(got)
	}
}
