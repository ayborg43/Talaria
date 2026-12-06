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

// offerRig is an agent whose model makes n calls to a plain tool in a row, then answers.
func offerRig(n int, withSkillTool bool) (*Agent, *scripted) {
	reg := tool.NewRegistry()
	reg.Register(tool.Tool{Name: "look", Run: func(context.Context, json.RawMessage) (string, error) { return "seen", nil }})
	if withSkillTool {
		reg.Register(tool.Tool{Name: "skill_save", NeedsApproval: true, Run: func(context.Context, json.RawMessage) (string, error) { return "created", nil }})
	}
	p := &scripted{}
	for i := 0; i < n; i++ {
		p.replies = append(p.replies, provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: string(rune('a' + i)), Name: "look", Arguments: `{}`}}})
	}
	p.replies = append(p.replies, provider.Message{Role: provider.RoleAssistant, Content: "done"})
	return &Agent{Provider: p, Model: "m", Tools: reg, System: "system", Approve: func(string, string) bool { return true }, OfferSkillAfter: 3}, p
}

func systemOf(msgs []provider.Message) string {
	if len(msgs) > 0 && msgs[0].Role == provider.RoleSystem {
		return msgs[0].Content
	}
	return ""
}

func TestALongTaskIsOfferedAsASkillOnlyFromTheThirdCallOn(t *testing.T) {
	a, p := offerRig(5, true)
	if _, err := a.Run(context.Background(), "do the thing"); err != nil {
		t.Fatal(err)
	}
	for i, seen := range p.seen {
		has := strings.Contains(systemOf(seen), "offering to save it as a skill")
		// Request i is made after i calls: the reminder is there once 3 have run.
		if has != (i >= 3) {
			t.Errorf("request %d: reminder present=%v", i, has)
		}
	}
	// It is a note for the rest of this run, never part of the conversation.
	for _, m := range a.Transcript() {
		if strings.Contains(m.Content, "as a skill") {
			t.Fatalf("the reminder was stored in the history: %q", m.Content)
		}
	}
	// And it asks for one line, with saving left to the person.
	if last := systemOf(p.seen[len(p.seen)-1]); !strings.Contains(last, "ONE line") || !strings.Contains(last, "until the person says yes") {
		t.Fatalf("the reminder does not ask for one line and a yes:\n%s", last)
	}
}

func TestAShortTaskOrAQuietAgentIsNeverOffered(t *testing.T) {
	for name, tweak := range map[string]func(a *Agent){
		"too few calls":      func(a *Agent) { a.OfferSkillAfter = 10 },
		"turned off":         func(a *Agent) { a.OfferSkillAfter = 0 },
		"read only":          func(a *Agent) { a.ReadOnly = true },
		"a subagent":         func(a *Agent) { a.Label = "helper" },
		"skills not allowed": func(a *Agent) { a.ToolAllowed = func(n string) bool { return n != "skill_save" } },
		"asked a minute ago": func(a *Agent) { a.lastOffer = time.Now().Add(-time.Minute) },
	} {
		a, p := offerRig(5, true)
		tweak(a)
		if _, err := a.Run(context.Background(), "x"); err != nil {
			t.Fatal(err)
		}
		for i, seen := range p.seen {
			if strings.Contains(systemOf(seen), "as a skill") {
				t.Errorf("%s: request %d carries the reminder", name, i)
			}
		}
	}
	a, p := offerRig(5, false) // no skill tool at all
	a.Run(context.Background(), "x")
	for _, seen := range p.seen {
		if strings.Contains(systemOf(seen), "as a skill") {
			t.Fatal("offered a skill with no way to save one")
		}
	}
}

func TestNothingIsOfferedOnceTheModelHasSavedOne(t *testing.T) {
	a, p := offerRig(0, true)
	p.replies = nil
	call := func(id, name string) provider.Message {
		return provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: `{}`}}}
	}
	p.replies = []provider.Message{call("1", "skill_save"), call("2", "look"), call("3", "look"), call("4", "look"), {Role: provider.RoleAssistant, Content: "done"}}
	if _, err := a.Run(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	for i, seen := range p.seen {
		if strings.Contains(systemOf(seen), "as a skill") {
			t.Errorf("request %d: offered after the skill was saved", i)
		}
	}
}

func TestTheReminderIsOfferedAgainOnlyAfterTheGap(t *testing.T) {
	a, p := offerRig(4, true)
	a.Run(context.Background(), "first")
	if !strings.Contains(systemOf(p.seen[len(p.seen)-1]), "as a skill") {
		t.Fatal("not offered the first time")
	}
	// A second long task straight after: not offered again.
	p2 := &scripted{}
	for i := 0; i < 4; i++ {
		p2.replies = append(p2.replies, provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: string(rune('p' + i)), Name: "look", Arguments: `{}`}}})
	}
	p2.replies = append(p2.replies, provider.Message{Role: provider.RoleAssistant, Content: "done"})
	a.Provider = p2
	a.Run(context.Background(), "second")
	for i, seen := range p2.seen {
		if strings.Contains(systemOf(seen), "as a skill") {
			t.Errorf("second task, request %d: offered again at once", i)
		}
	}
	// After the gap it is.
	a.lastOffer = time.Now().Add(-skillOfferGap - time.Minute)
	p3 := &scripted{}
	for i := 0; i < 4; i++ {
		p3.replies = append(p3.replies, provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: string(rune('x' + i)), Name: "look", Arguments: `{}`}}})
	}
	p3.replies = append(p3.replies, provider.Message{Role: provider.RoleAssistant, Content: "done"})
	a.Provider = p3
	a.Run(context.Background(), "third")
	if !strings.Contains(systemOf(p3.seen[len(p3.seen)-1]), "as a skill") {
		t.Error("not offered after the gap")
	}
}
