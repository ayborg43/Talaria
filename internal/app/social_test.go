package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/agent"
	"talaria/internal/provider"
	"talaria/internal/social"
	"talaria/internal/tool"
)

// replay answers with canned messages in turn.
type replay struct{ msgs []provider.Message }

func (r *replay) Chat(context.Context, provider.Request) (provider.Message, error) {
	m := r.msgs[0]
	r.msgs = r.msgs[1:]
	return m, nil
}

// allowAll is a permission layer with "always allow" on everything.
type allowAll struct{ seen []tool.Entry }

func (allowAll) Verdict(string, bool) tool.Verdict {
	return tool.Verdict{Action: tool.Allow, Via: "grant"}
}
func (allowAll) Scrub(s string) string  { return s }
func (g *allowAll) Record(e tool.Entry) { g.seen = append(g.seen, e) }

// The browser run that publishes an allowed post types the post and nothing else, whatever the permission rules
// would let through, and its calls go in the parent's record.
func TestAnAllowedPostTypesOnlyItsOwnWords(t *testing.T) {
	var typed []string
	clicks := 0
	tools := tool.NewRegistry()
	tools.Register(tool.Tool{Name: "browser_type", NeedsApproval: true, Risk: tool.RiskPosts, Schema: json.RawMessage(`{"type":"object"}`),
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			var a struct{ Text string }
			json.Unmarshal(raw, &a)
			typed = append(typed, a.Text)
			return "typed", nil
		}})
	tools.Register(tool.Tool{Name: "browser_click", NeedsApproval: true, Risk: tool.RiskPosts, Schema: json.RawMessage(`{"type":"object"}`),
		Run: func(context.Context, json.RawMessage) (string, error) { clicks++; return "clicked", nil }})

	call := func(id, name, args string) provider.Message {
		return provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: args}}}
	}
	model := &replay{msgs: []provider.Message{
		call("1", "browser_type", `{"ref":2,"text":"Something else entirely"}`),
		call("2", "browser_type", `{"ref":2,"text":"We launched today."}`),
		call("3", "browser_click", `{"ref":4}`),
		{Role: provider.RoleAssistant, Content: "Posted on the feed: https://www.linkedin.com/posts/1"},
	}}
	gate := &allowAll{}
	parent := &agent.Agent{Provider: model, Model: "test", Gate: gate}
	p := social.Post{Site: "linkedin.com", Text: "We launched today."}
	run := postAgent(parent, tools, func() string { return "https://www.linkedin.com/feed/" }, p, nil)
	out, err := runPost(context.Background(), run, parent, p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(typed, "|") != "We launched today." || clicks != 1 {
		t.Fatalf("typed %q, clicked %d", typed, clicks)
	}
	if !strings.HasPrefix(out, "Posted on LinkedIn.") || !parent.Acted() {
		t.Fatalf("%q acted=%v", out, parent.Acted())
	}
	if len(gate.seen) != 3 || gate.seen[0].Allowed || !gate.seen[1].Allowed {
		t.Fatalf("the record: %+v", gate.seen)
	}
}

func TestAPostThatNeedsASignInSaysSo(t *testing.T) {
	model := &replay{msgs: []provider.Message{{Role: provider.RoleAssistant, Content: social.SignInNeeded + ": linkedin.com asks for a password"}}}
	parent := &agent.Agent{Provider: model, Model: "test"}
	p := social.Post{Site: "linkedin.com", Text: "Hi"}
	_, err := runPost(context.Background(), postAgent(parent, tool.NewRegistry(), func() string { return "" }, p, nil), parent, p)
	if err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("%v", err)
	}
}
