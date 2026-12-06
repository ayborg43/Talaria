package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"talaria/internal/provider"
	"talaria/internal/tool"
)

func restoreRig() *Agent {
	reg := tool.NewRegistry()
	reg.Register(tool.Tool{Name: "send", NeedsApproval: true, Run: func(context.Context, json.RawMessage) (string, error) { return "sent", nil }})
	reg.Register(tool.Tool{Name: "look", Run: func(context.Context, json.RawMessage) (string, error) { return "seen", nil }})
	return &Agent{Provider: &scripted{}, Model: "m", Tools: reg}
}

// A stop can leave a stored turn whose calls were asked for and never answered. Taking it up again must give every
// call an answer (a model refuses a history without them), and must not let a call that changes something look as
// though it never happened.
func TestACallThatNeverGotAnAnswerIsSettledWhenAConversationIsTakenUp(t *testing.T) {
	a := restoreRig()
	a.Restore([]provider.Message{
		{Role: provider.RoleUser, Content: "mail Sam and check the log"},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{
			{ID: "1", Name: "send", Arguments: `{"to":"sam"}`},
			{ID: "2", Name: "look", Arguments: `{}`},
			{ID: "3", Name: "look", Arguments: `{"again":true}`},
		}},
		{Role: provider.RoleTool, ToolCallID: "3", Content: "seen"},
	})
	answers := map[string]string{}
	var asked []string
	for _, m := range a.Transcript() {
		if m.Role == provider.RoleAssistant {
			for _, c := range m.ToolCalls {
				asked = append(asked, c.ID)
			}
		}
		if m.Role == provider.RoleTool {
			answers[m.ToolCallID] = m.Content
		}
	}
	for _, id := range asked {
		if answers[id] == "" {
			t.Errorf("call %s has no answer", id)
		}
	}
	if answers["3"] != "seen" {
		t.Errorf("an answer that was stored was changed: %q", answers["3"])
	}
	if !strings.Contains(answers["1"], "do not repeat it") || !a.WasUncertain("send", `{"to":"sam"}`) {
		t.Errorf("a call that sends may have gone out: %q uncertain=%v", answers["1"], a.WasUncertain("send", `{"to":"sam"}`))
	}
	if strings.Contains(answers["2"], "do not repeat") || a.WasUncertain("look", `{}`) || !strings.Contains(answers["2"], "run it again only if it is still needed") {
		t.Errorf("a plain read is simply run again if needed: %q", answers["2"])
	}
	// The repeat is then asked about, with the warning, and never run on the model's say-so.
	if !a.unsureCalls().has(callKey("send", `{"to":"sam"}`)) {
		t.Error("not remembered as uncertain")
	}
}

func TestAWholeTranscriptNeedsNoRepair(t *testing.T) {
	a := restoreRig()
	in := []provider.Message{
		{Role: provider.RoleUser, Content: "hi"},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "send", Arguments: `{}`}}},
		{Role: provider.RoleTool, ToolCallID: "1", Content: "sent"},
		{Role: provider.RoleAssistant, Content: "done"},
	}
	a.Restore(in)
	if got := a.Transcript(); len(got) != len(in) || a.WasUncertain("send", `{}`) {
		t.Fatalf("%d messages, uncertain=%v", len(got), a.WasUncertain("send", `{}`))
	}
}

// A tool that gives up when it is cut off reports its own error; the request may already have gone out.
func TestAToolThatFailsAsItIsCutOffIsUncertain(t *testing.T) {
	reg := tool.NewRegistry()
	reg.Register(tool.Tool{Name: "send", NeedsApproval: true, Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}})
	a := &Agent{Provider: &scripted{}, Model: "m", Tools: reg, ToolTimeout: 20 * time.Millisecond, Approve: func(string, string) bool { return true }}
	got, err := a.CallApproved(context.Background(), "send", json.RawMessage(`{"to":"sam"}`))
	if err == nil || !strings.Contains(err.Error(), "not known whether") || got != "" || !a.WasUncertain("send", `{"to":"sam"}`) {
		t.Fatalf("%q %v uncertain=%v", got, err, a.WasUncertain("send", `{"to":"sam"}`))
	}
}
