package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"talaria/internal/tool"
)

// When the notes are full, one call can take stale entries out and write the new one, rather than a remove and then
// a replace, each asked for separately.
func TestFullNotesMakeRoomInOneCall(t *testing.T) {
	n := &Notes{Dir: t.TempDir()}
	filler := strings.Repeat("x", 500)
	for i := range 4 {
		if err := n.Add(Agent, string(rune('a'+i))+" stale "+filler, ""); err != nil {
			t.Fatal(err)
		}
	}
	reg := tool.NewRegistry()
	RegisterTools(reg, n, nil, "s1", "", func() []string { return nil })
	tl, _ := reg.Get("memory")
	run := func(args string) (string, error) { return tl.Run(context.Background(), json.RawMessage(args)) }

	long := "b fresh " + strings.Repeat("y", 900)
	_, err := run(`{"action":"replace","target":"memory","old":"b stale","content":"` + long + `"}`)
	if !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "drop") {
		t.Fatalf("a replace that does not fit should say to pass drop: %v", err)
	}
	if _, err := run(`{"action":"replace","target":"memory","old":"b stale","content":"` + long + `","drop":["a stale"]}`); err != nil {
		t.Fatalf("replace with drop: %v", err)
	}
	entries, _ := n.load(Agent)
	if len(entries) != 3 || !strings.HasPrefix(entries[0].Text, "b fresh") {
		t.Fatalf("a should be gone and b replaced: %+v", entries)
	}
	if _, err := run(`{"action":"add","target":"memory","content":"new one","drop":["c stale","d stale"]}`); err != nil {
		t.Fatalf("add with drop: %v", err)
	}
	if entries, _ = n.load(Agent); len(entries) != 2 {
		t.Fatalf("c and d should be gone: %+v", entries)
	}
	if _, err := run(`{"action":"replace","target":"memory","old":"new one","content":"newer","drop":["new one"]}`); err == nil {
		t.Fatal("dropping the note being changed should be refused")
	}
	if _, err := run(`{"action":"add","target":"memory","content":"z","drop":["no such"]}`); err == nil {
		t.Fatal("a drop that matches nothing should be refused, changing nothing")
	}
}
