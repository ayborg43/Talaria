package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"talaria/internal/provider"
	"talaria/internal/tool"
)

// unsureRig is an agent with a "send" tool that changes something: its first call ends without a clear answer
// (the connection was lost), and later ones succeed.
type unsureRig struct {
	a      *Agent
	gate   *fakeGate
	ran    atomic.Int32
	asked  []string
	why    []string
	answer bool // what the user says when asked
	p      *scripted
}

func newUnsureRig(t *testing.T, calls ...provider.ToolCall) *unsureRig {
	t.Helper()
	r := &unsureRig{gate: &fakeGate{rulings: map[string]Verdict{"send": {Action: Allow, Via: "grant"}}}}
	reg := tool.NewRegistry()
	reg.Register(tool.Tool{Name: "send", NeedsApproval: true, Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		if r.ran.Add(1) == 1 {
			return "", tool.Uncertain(errors.New("the connection was lost"))
		}
		return "sent", nil
	}})
	reg.Register(tool.Tool{Name: "look", Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}})
	var replies []provider.Message
	for i, c := range calls {
		c.ID = string(rune('a' + i))
		replies = append(replies, provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{c}})
	}
	replies = append(replies, provider.Message{Role: provider.RoleAssistant, Content: "done"})
	r.p = &scripted{replies: replies}
	r.a = &Agent{Provider: r.p, Model: "m", Tools: reg, Gate: r.gate,
		Approve: func(name, args string) bool { r.asked = append(r.asked, name); return r.answer }}
	return r
}

func (r *unsureRig) run(t *testing.T) {
	t.Helper()
	if _, err := r.a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
}

func (r *unsureRig) statuses() []string {
	var out []string
	for _, e := range r.gate.entries {
		out = append(out, e.Status)
	}
	return out
}

// toolText is what the model was told about the n-th tool call (0 is the first).
func (r *unsureRig) toolText(n int) string {
	last := r.p.seen[len(r.p.seen)-1]
	i := 0
	for _, m := range last {
		if m.Role == provider.RoleTool {
			if i == n {
				return m.Content
			}
			i++
		}
	}
	return ""
}

func TestACallThatEndedWithoutAnAnswerIsNeverRunAgainOnItsOwn(t *testing.T) {
	r := newUnsureRig(t,
		call("send", `{"to":"lena","note":"report"}`),
		call("send", `{"note":"report","to":"lena"}`), // the same call, its arguments in another order
		call("send", `{"to":"ana","note":"report"}`),  // a different call
	)
	r.run(t)

	if got := r.toolText(0); !strings.Contains(got, "not known whether") || !strings.Contains(got, "do not repeat it") {
		t.Errorf("the model must be told the outcome is unknown, got %q", got)
	}
	if len(r.asked) != 1 {
		t.Fatalf("only the repeat is asked about, even though a grant allowed it before: %v", r.asked)
	}
	if got := r.toolText(1); !strings.Contains(got, "not run") || !strings.Contains(got, "may already have happened") {
		t.Errorf("a repeat the user did not allow is not run, got %q", got)
	}
	if r.ran.Load() != 2 { // the first attempt and the different call; not the repeat
		t.Errorf("ran %d times", r.ran.Load())
	}
	if got := strings.Join(r.statuses(), ","); got != "uncertain,not run,ok" {
		t.Errorf("log statuses = %s", got)
	}
	if r.gate.entries[1].Via != "uncertain earlier" {
		t.Errorf("the log should say why it asked, got via %q", r.gate.entries[1].Via)
	}
}

func TestTheUserCanAllowTheSameCallAgainAndThenItIsNoLongerInDoubt(t *testing.T) {
	same := `{"to":"lena"}`
	r := newUnsureRig(t, call("send", same), call("send", same), call("send", same))
	r.answer = true
	r.run(t)
	if len(r.asked) != 1 {
		t.Fatalf("asked %v: once for the repeat, and not again after it ran and answered", r.asked)
	}
	if r.ran.Load() != 3 || strings.Join(r.statuses(), ",") != "uncertain,ok,ok" {
		t.Errorf("ran %d, statuses %v", r.ran.Load(), r.statuses())
	}
}

func TestNobodyToAskMeansTheRepeatIsRefused(t *testing.T) {
	r := newUnsureRig(t, call("send", `{"to":"lena"}`), call("send", `{"to":"lena"}`))
	r.a.Approve = nil // a scheduled job
	r.run(t)
	if r.ran.Load() != 1 || !strings.Contains(r.toolText(1), "not run") {
		t.Fatalf("ran %d: %q", r.ran.Load(), r.toolText(1))
	}
}

func TestADeferredRequestSaysItIsARepeat(t *testing.T) {
	r := newUnsureRig(t, call("send", `{"to":"lena"}`), call("send", `{"to":"lena"}`))
	r.a.Defer = func(_ context.Context, req Request) (string, bool) {
		r.why = append(r.why, req.Why)
		return "waiting for the user", true
	}
	r.run(t)
	if len(r.why) != 1 || !strings.Contains(r.why[0], "ended without a clear answer") {
		t.Fatalf("the user is told why they are asked again: %q", r.why)
	}
	if r.ran.Load() != 1 {
		t.Fatalf("ran %d", r.ran.Load())
	}
}

func TestATimedOutCallThatChangesThingsIsUncertainButAReadIsNot(t *testing.T) {
	reg := tool.NewRegistry()
	var sent atomic.Int32
	reg.Register(tool.Tool{Name: "send", NeedsApproval: true, Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		sent.Add(1)
		<-ctx.Done()
		return "", ctx.Err()
	}})
	var looked atomic.Int32
	reg.Register(tool.Tool{Name: "look", Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		looked.Add(1)
		<-ctx.Done()
		return "", ctx.Err()
	}})
	gate := &fakeGate{rulings: map[string]Verdict{"send": {Action: Allow, Via: "grant"}}}
	var asked int
	p := &scripted{replies: []provider.Message{
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "a", Name: "send", Arguments: `{"x":1}`}}},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "b", Name: "send", Arguments: `{"x":1}`}}},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "look", Arguments: `{}`}}},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "d", Name: "look", Arguments: `{}`}}},
		{Role: provider.RoleAssistant, Content: "done"},
	}}
	a := &Agent{Provider: p, Model: "m", Tools: reg, Gate: gate, ToolTimeout: 30 * time.Millisecond,
		Approve: func(string, string) bool { asked++; return false }}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if sent.Load() != 1 || asked != 1 {
		t.Errorf("a send that timed out is not run again: sent %d, asked %d", sent.Load(), asked)
	}
	if looked.Load() != 2 {
		t.Errorf("a read that timed out can simply be tried again: looked %d", looked.Load())
	}
	var statuses []string
	for _, e := range gate.entries {
		statuses = append(statuses, e.Status)
	}
	if got := strings.Join(statuses, ","); got != "uncertain,not run,error,error" {
		t.Errorf("log statuses = %s", got)
	}
}

// A call the user approved from a card runs on a copy of the agent; what it learns about the call must reach
// the conversation, or the model could ask for the same thing again.
func TestAnApprovedCallThatEndsUncertainIsRememberedByTheConversation(t *testing.T) {
	r := newUnsureRig(t, call("send", `{"to":"lena"}`))
	if _, err := r.a.CallApproved(context.Background(), "send", json.RawMessage(`{"to":"lena"}`)); err == nil || !strings.Contains(err.Error(), "not known whether") {
		t.Fatalf("the approved call ended uncertain and should say so: %v", err)
	}
	r.run(t) // the model now asks for the same call
	if len(r.asked) != 1 || r.ran.Load() != 1 {
		t.Fatalf("asked %v, ran %d", r.asked, r.ran.Load())
	}
}
