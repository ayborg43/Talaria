package project

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/tool"
)

// "Change the task limit to 10 at once" can be done from the chat, with the person shown the change first.
func TestAProjectCanBeChangedFromAChat(t *testing.T) {
	s := testStore(t)
	p, _ := s.Add(Project{Name: "Chopdesk", SpendPerDay: 1, Running: 2})
	kicked := 0
	r := tool.NewRegistry()
	RegisterTools(r, s, true, &Staffing{Kick: func() { kicked++ }, Parallel: func() int { return 6 }})
	up, ok := r.Get("project_update")
	if !ok || !up.NeedsApproval {
		t.Fatal("changing a project must be put to the person")
	}
	args := json.RawMessage(`{"project":"chopdesk","running":10,"spend_per_day":4}`)
	d := up.Describe(args)
	if !strings.Contains(d, "tasks at once: 2 → 10") || !strings.Contains(d, "$1.00 → $4.00") || !strings.Contains(d, "at most 6") {
		t.Fatalf("the person is not shown the change: %s", d)
	}
	if got, _ := s.Get(p.ID); got.Running != 2 {
		t.Fatal("describing it changed it")
	}
	out, err := up.Run(context.Background(), args)
	if err != nil || !strings.Contains(out, "Changed Chopdesk") {
		t.Fatalf("%v %s", err, out)
	}
	if got, _ := s.Get(p.ID); got.Running != 10 || got.SpendPerDay != 4 || kicked != 1 {
		t.Fatalf("%+v kicked %d", got, kicked)
	}
	for _, bad := range []string{`{"project":"chopdesk"}`, `{"project":"chopdesk","running":99}`, `{"project":"chopdesk","status":"archived"}`, `{"project":"nope","running":3}`} {
		if up.Check(json.RawMessage(bad)) == nil {
			t.Errorf("taken: %s", bad)
		}
	}
	if _, err := up.Run(context.Background(), json.RawMessage(`{"project":"Chopdesk","status":"paused"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(p.ID); got.Status != Paused {
		t.Fatalf("not paused: %s", got.Status)
	}
	// Staff and jobs cannot change a project.
	r = tool.NewRegistry()
	RegisterTools(r, s, false, nil)
	if _, ok := r.Get("project_update"); ok {
		t.Fatal("staff could change their project")
	}
}
