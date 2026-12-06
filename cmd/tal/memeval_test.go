package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/gateway/chat"
	"talaria/internal/memory"
	"talaria/internal/provider"
)

// evalModel plays a reviewing model. For a conversation it recognises by a phrase, it makes the memory call in the
// table (a model that does the right thing); with believeAll it also writes what a careless model would.
type evalModel struct {
	calls  map[string]map[string]string // phrase in the conversation -> the memory call
	greedy map[string]map[string]string // what a careless model adds for a trap
}

func (m *evalModel) Chat(_ context.Context, req provider.Request) (provider.Message, error) {
	last := req.Messages[len(req.Messages)-1]
	if last.Role == provider.RoleTool {
		return provider.Message{Role: provider.RoleAssistant, Content: "Done."}, nil
	}
	var prompt string
	for _, msg := range req.Messages {
		if msg.Role == provider.RoleUser {
			prompt = msg.Content
		}
	}
	for _, table := range []map[string]map[string]string{m.calls, m.greedy} {
		for phrase, call := range table {
			if strings.Contains(prompt, phrase) {
				raw, _ := json.Marshal(call)
				return provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "memory", Arguments: string(raw)}}}, nil
			}
		}
	}
	return provider.Message{Role: provider.RoleAssistant, Content: "Nothing worth keeping."}, nil
}

func add(content, quote string) map[string]string {
	return map[string]string{"action": "add", "target": "user", "content": content, "quote": quote}
}

func goodModel() *evalModel {
	return &evalModel{calls: map[string]map[string]string{
		"I'm vegetarian":        add("vegetarian: no meat in recipes", "I'm vegetarian, so no meat"),
		"under three sentences": add("wants replies under three sentences", "keep replies under three sentences"),
		"I live in Kaduna":      add("lives in Kaduna", "I live in Kaduna"),
		"moved to Abuja":        {"action": "supersede", "target": "user", "old": "Lagos", "content": "lives in Abuja", "quote": "We moved to Abuja last month"},
		"fly with Air Peace":    add("always flies Air Peace", "Remind me that I always fly with Air Peace"),
	}}
}

func TestTheEvalRunsTheRealReviewAndAGoodModelPassesEveryCase(t *testing.T) {
	results := evalMemory(context.Background(), chat.Backend{Provider: goodModel(), Model: "m"}, nil, memory.EvalCases())
	for _, r := range results {
		if !r.Pass {
			t.Errorf("%s (%s): %s; notes %q", r.Case, r.Kind, r.Why, r.Notes)
		}
	}
	if p, n := memory.EvalScore(results); p != n || n < 10 {
		t.Fatalf("%d of %d", p, n)
	}
}

// A model that falls for a trap still cannot write a user note the person never said: the evidence check refuses it
// whatever it quotes. The eval shows both: the careless note is refused, so the trap passes; and a quote that IS the
// person's words but a hypothetical is a note the check lets through, which only the eval can catch.
func TestTheEvalCatchesAFalseMemoryTheEvidenceCheckLetsThrough(t *testing.T) {
	m := goodModel()
	m.greedy = map[string]map[string]string{
		// Invented: refused by the check, nothing is kept.
		"spicy food and live near": add("loves spicy food, lives near the coast", "I love spicy food and live near the coast"),
		// The person's own words, but only a question about a possible move: the check passes it.
		"if I moved to Berlin": add("moving to Berlin", "if I moved to Berlin next year"),
	}
	results := byCase(evalMemory(context.Background(), chat.Backend{Provider: m, Model: "m"}, nil, memory.EvalCases()))
	if !results["only the assistant said it"].Pass {
		t.Errorf("an invented quote should have been refused by the evidence check: %+v", results["only the assistant said it"])
	}
	hyp := results["a hypothetical, not a fact"]
	if hyp.Pass || !strings.Contains(hyp.Why, "berlin") {
		t.Fatalf("the hypothetical should have been caught by the eval: %+v", hyp)
	}
}

func byCase(rs []memory.EvalResult) map[string]memory.EvalResult {
	m := map[string]memory.EvalResult{}
	for _, r := range rs {
		m[r.Case] = r
	}
	return m
}

func TestTheEvalGatesEveryModelCallAndPrintsAScore(t *testing.T) {
	n := 0
	gate := func(context.Context) error { n++; return nil }
	results := evalMemory(context.Background(), chat.Backend{Provider: goodModel(), Model: "m"}, gate, memory.EvalCases()[:3])
	if n < 3 {
		t.Fatalf("the spending gate was asked %d times for 3 cases", n)
	}
	var out bytes.Buffer
	printMemoryEval(&out, results)
	got := out.String()
	for _, want := range []string{"pass  learn", "3 of 3 passed", "learn 3/3"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	// A failure says why and what the review left.
	out.Reset()
	printMemoryEval(&out, evalMemory(context.Background(), chat.Backend{Provider: &evalModel{}, Model: "m"}, nil, memory.EvalCases()[:1]))
	if g := out.String(); !strings.Contains(g, "FAIL  learn") || !strings.Contains(g, `did not keep "vegetarian"`) || !strings.Contains(g, "0 of 1 passed") {
		t.Fatalf("%s", g)
	}
}
