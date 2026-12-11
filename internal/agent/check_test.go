package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"talaria/internal/provider"
	"talaria/internal/tool"
)

// A call its tool says cannot work is refused before anyone is asked: it is neither put to the user nor left
// waiting for their approval, so allowing it later cannot run it. A call that passes the check is asked as usual.
func TestACallThatCannotWorkIsRefusedBeforeAnyoneIsAsked(t *testing.T) {
	reg := tool.NewRegistry()
	var ran int
	reg.Register(tool.Tool{Name: "hand", NeedsApproval: true,
		Check: func(raw json.RawMessage) error {
			if strings.Contains(string(raw), "ghost") {
				return errors.New(`there is no saved agent called "ghost"`)
			}
			return nil
		},
		Run: func(context.Context, json.RawMessage) (string, error) { ran++; return "done", nil }})
	p := &scripted{replies: []provider.Message{
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "a", Name: "hand", Arguments: `{"agent":"ghost"}`}}},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "b", Name: "hand", Arguments: `{"agent":"Kai"}`}}},
		{Role: provider.RoleAssistant, Content: "done"},
	}}
	var asked, deferred []string
	a := &Agent{Provider: p, Model: "m", Tools: reg,
		Approve: func(_, shown string) bool { asked = append(asked, shown); return true },
		Defer: func(_ context.Context, r Request) (string, bool) {
			deferred = append(deferred, r.Args)
			return "", false // nobody to put it to later: asked now instead
		}}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(deferred) != 1 || strings.Contains(deferred[0], "ghost") || len(asked) != 1 || strings.Contains(asked[0], "ghost") {
		t.Fatalf("the broken call was put to the user: deferred %q, asked %q", deferred, asked)
	}
	if ran != 1 {
		t.Fatalf("ran %d", ran)
	}
	var said string
	for _, m := range a.Transcript() {
		if m.Role == provider.RoleTool && strings.Contains(m.Content, "ghost") {
			said = m.Content
		}
	}
	if !strings.Contains(said, "error:") {
		t.Fatalf("the model is not told why: %q", said)
	}
	if _, err := a.CallApproved(context.Background(), "hand", json.RawMessage(`{"agent":"ghost"}`)); err == nil || ran != 1 {
		t.Fatalf("an allowed call that cannot work ran: %v, ran %d", err, ran)
	}
}
