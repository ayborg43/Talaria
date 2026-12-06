package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/tool"
)

func TestMemoryAndSearchTools(t *testing.T) {
	dir := t.TempDir()
	notes := &Notes{Dir: dir}
	sessions, err := OpenSessions(dir + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()
	prev, _ := sessions.Start()
	sessions.Add(prev, "user", "remember the quokka migration plan")
	cur, _ := sessions.Start()
	sessions.Add(cur, "user", "I like terse answers, please")

	reg := tool.NewRegistry()
	RegisterTools(reg, notes, sessions, cur, "", func() []string { m, _ := sessions.PersonSaid(""); return m })
	run := func(name, args string) (string, error) {
		tl, ok := reg.Get(name)
		if !ok {
			t.Fatalf("tool %s not registered", name)
		}
		return tl.Run(context.Background(), json.RawMessage(args))
	}

	out, err := run("memory", `{"action":"add","target":"user","content":"likes terse answers","quote":"like terse answers"}`)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("memory add: %q %v", out, err)
	}
	if _, err := run("memory", `{"action":"nope","target":"user"}`); err == nil {
		t.Fatal("unknown action should error")
	}
	if p := notes.Prompt(); !strings.Contains(p, "likes terse answers") {
		t.Fatalf("note not saved: %s", p)
	}

	out, err = run("session_search", `{"query":"quokka"}`)
	if err != nil || !strings.Contains(out, prev) {
		t.Fatalf("session_search: %q %v", out, err)
	}
	if out, _ := run("session_search", `{"query":"zebra"}`); !strings.Contains(out, "no matches") {
		t.Fatalf("expected no matches, got %q", out)
	}
}

func TestSessionSearchToolOmittedWithoutDB(t *testing.T) {
	reg := tool.NewRegistry()
	RegisterTools(reg, &Notes{Dir: t.TempDir()}, nil, "", "", nil)
	if _, ok := reg.Get("session_search"); ok {
		t.Fatal("session_search should not register without a database")
	}
	if _, ok := reg.Get("memory"); !ok {
		t.Fatal("memory tool should still register")
	}
}

// A note that looks like it corrects an older one is added, and the model is told of the older one in the same answer,
// so it can supersede it at once instead of leaving two notes that disagree.
func TestAddingANoteLikeAnOldOneSaysSoSoItCanBeSuperseded(t *testing.T) {
	notes := &Notes{Dir: t.TempDir()}
	notes.Add(User, "Lives in Lagos", "s0")
	said := []string{"I moved to Abuja last month, so I live in Abuja now"}
	reg := tool.NewRegistry()
	RegisterTools(reg, notes, nil, "s1", "", func() []string { return said })
	run := func(args string) string {
		tl, _ := reg.Get("memory")
		out, err := tl.Run(context.Background(), json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := run(`{"action":"add","target":"user","content":"Lives in Abuja","quote":"I live in Abuja now"}`)
	if !strings.Contains(out, "Similar notes are already stored") || !strings.Contains(out, `"Lives in Lagos"`) || !strings.Contains(out, "action=supersede") {
		t.Fatalf("%s", out)
	}
	// The model does as it is told: the old note goes, and nothing says so a second time.
	out = run(`{"action":"supersede","target":"user","old":"Lagos","content":"Lives in Abuja","quote":"I live in Abuja now"}`)
	if strings.Contains(out, "Similar") {
		t.Fatalf("%s", out)
	}
	if p := notes.Prompt(); strings.Contains(p, "Lagos") {
		t.Fatalf("the old note is still there:\n%s", p)
	}
	// An unrelated note gets no hint.
	if out := run(`{"action":"add","target":"user","content":"Allergic to penicillin","quote":"so I live in Abuja now"}`); strings.Contains(out, "Similar") {
		t.Fatalf("%s", out)
	}
}
