package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"talaria/internal/provider"
	"talaria/internal/tool"
)

// compactFake answers a request to write notes (recognised by its system prompt) with a fixed note, and anything else
// with "ok", and records both.
type compactFake struct {
	summaries int
	inputs    []string
	fail      bool
	seen      [][]provider.Message
}

func (f *compactFake) Chat(_ context.Context, req provider.Request) (provider.Message, error) {
	if len(req.Messages) > 0 && strings.HasPrefix(req.Messages[0].Content, "You condense") {
		f.summaries++
		f.inputs = append(f.inputs, req.Messages[1].Content)
		if f.fail {
			return provider.Message{}, errors.New("the model is down")
		}
		return provider.Message{Role: provider.RoleAssistant, Content: fmt.Sprintf("NOTES %d: the user wants a plan", f.summaries)}, nil
	}
	f.seen = append(f.seen, append([]provider.Message(nil), req.Messages...))
	return provider.Message{Role: provider.RoleAssistant, Content: "ok"}, nil
}

// pairs is a conversation of n question and answer pairs, each message about size characters long.
func pairs(n, size int) []provider.Message {
	var out []provider.Message
	for i := 0; i < n; i++ {
		out = append(out,
			provider.Message{Role: provider.RoleUser, Content: fmt.Sprintf("question %d ", i) + strings.Repeat("q", size)},
			provider.Message{Role: provider.RoleAssistant, Content: fmt.Sprintf("answer %d ", i) + strings.Repeat("a", size)})
	}
	return out
}

func compactAgent(p provider.Provider, at int) *Agent {
	a := newAgent(p)
	a.System = "sys"
	a.CompactAt = at
	return a
}

func TestAShortConversationIsSentWhole(t *testing.T) {
	f := &compactFake{}
	a := compactAgent(f, 120_000)
	a.Restore(pairs(3, 500))
	if _, err := a.Run(context.Background(), "next"); err != nil {
		t.Fatal(err)
	}
	if f.summaries != 0 || len(f.seen[0]) != 1+6+1 {
		t.Fatalf("summaries=%d sent=%d", f.summaries, len(f.seen[0]))
	}
}

func TestALongConversationSendsASummaryAndTheNewestTurnsAndKeepsTheStoredOneWhole(t *testing.T) {
	f := &compactFake{}
	a := compactAgent(f, 40_000)
	a.Restore(pairs(12, 5000)) // 120,000 characters
	if _, err := a.Run(context.Background(), "next question"); err != nil {
		t.Fatal(err)
	}
	if f.summaries != 1 {
		t.Fatalf("%d summaries", f.summaries)
	}
	sent := f.seen[0]
	if sent[0].Role != provider.RoleSystem || sent[0].Content != "sys" {
		t.Fatalf("the system prompt is not first: %+v", sent[0])
	}
	note := sent[1]
	if note.Role != provider.RoleUser || !strings.Contains(note.Content, "not something the user said") || !strings.Contains(note.Content, "NOTES 1: the user wants a plan") {
		t.Fatalf("the summary is not framed as a note: %q", note.Content)
	}
	last := sent[len(sent)-1]
	if last.Role != provider.RoleUser || last.Content != "next question" {
		t.Fatalf("the newest thing the user said is not last: %+v", last)
	}
	if !strings.HasPrefix(sent[2].Content, "question 11 ") {
		t.Fatalf("the newest turns are not kept word for word: %q", sent[2].Content[:20])
	}
	if got := sizeOf(sent); got > 40_000 {
		t.Fatalf("still %d characters sent", got)
	}
	// What the writer was shown includes the old turns, and was told not to obey them.
	if !strings.Contains(f.inputs[0], "question 0 ") {
		t.Fatal("the writer did not see the oldest turn")
	}
	// The stored conversation is whole: 24 messages, the new question and its answer.
	tr := a.Transcript()
	if len(tr) != 26 || !strings.HasPrefix(tr[0].Content, "question 0 ") {
		t.Fatalf("the transcript has %d messages", len(tr))
	}
}

func TestTheSummaryIsMadeOnceAndGrowsOnlyWhenTheConversationDoes(t *testing.T) {
	f := &compactFake{}
	a := compactAgent(f, 40_000)
	a.Restore(pairs(12, 5000))
	a.Run(context.Background(), "one")
	a.Run(context.Background(), "two") // fits now: no new summary
	if f.summaries != 1 {
		t.Fatalf("%d summaries for a conversation that did not grow past the limit again", f.summaries)
	}
	for i := 0; i < 20; i++ { // a lot more is said
		a.messages = append(a.messages, pairs(1, 5000)...)
	}
	a.Run(context.Background(), "three")
	if f.summaries != 2 || !strings.Contains(f.inputs[1], "Earlier notes:\nNOTES 1") {
		t.Fatalf("summaries=%d, and the second did not fold in the first: %.80s", f.summaries, f.inputs[len(f.inputs)-1])
	}
	last := f.seen[len(f.seen)-1]
	if n := strings.Count(last[1].Content, "NOTES"); n != 1 || !strings.Contains(last[1].Content, "NOTES 2") {
		t.Fatalf("the model is sent %d summaries: %q", n, last[1].Content)
	}
}

func TestAToolAnswerIsNeverPartedFromItsCall(t *testing.T) {
	for _, at := range []int{9_000, 12_000, 15_001, 22_222, 30_000, 41_000} {
		var conv []provider.Message
		for i := 0; i < 14; i++ {
			id := fmt.Sprintf("c%d", i)
			conv = append(conv,
				provider.Message{Role: provider.RoleUser, Content: fmt.Sprintf("u%d %s", i, strings.Repeat("x", 900))},
				provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: id, Name: "read_file", Arguments: "{}"}, {ID: id + "b", Name: "read_file", Arguments: "{}"}}},
				provider.Message{Role: provider.RoleTool, ToolCallID: id, Content: strings.Repeat("r", 1300)},
				provider.Message{Role: provider.RoleTool, ToolCallID: id + "b", Content: strings.Repeat("s", 1300)},
				provider.Message{Role: provider.RoleAssistant, Content: "done " + strings.Repeat("d", 700)})
		}
		f := &compactFake{}
		a := compactAgent(f, at)
		a.Restore(conv)
		a.Run(context.Background(), "again")
		sent := f.seen[0]
		answered := map[string]bool{}
		open := map[string]bool{}
		for i, m := range sent {
			switch m.Role {
			case provider.RoleAssistant:
				for _, tc := range m.ToolCalls {
					open[tc.ID] = true
				}
			case provider.RoleTool:
				if !open[m.ToolCallID] {
					t.Fatalf("at %d: message %d answers a call that is not in what was sent", at, i)
				}
				answered[m.ToolCallID] = true
			}
		}
		for id := range open {
			if !answered[id] {
				t.Fatalf("at %d: call %s was sent without its answer", at, id)
			}
		}
		if sent[len(sent)-1].Content != "again" {
			t.Fatalf("at %d: the newest message is not last", at)
		}
	}
}

func TestAFailedSummaryDoesNotStopTheConversationAndIsTriedAgainLater(t *testing.T) {
	f := &compactFake{fail: true}
	a := compactAgent(f, 40_000)
	a.Restore(pairs(12, 5000))
	if _, err := a.Run(context.Background(), "one"); err != nil {
		t.Fatalf("a failed summary stopped the run: %v", err)
	}
	if len(f.seen[0]) != 1+24+1 {
		t.Fatalf("a conversation that could not be summarized was cut to %d messages", len(f.seen[0]))
	}
	a.Run(context.Background(), "two")
	if f.summaries != 1 {
		t.Fatalf("it tried again at once: %d", f.summaries)
	}
	for i := 0; i < compactRetryAfter; i++ {
		a.messages = append(a.messages, provider.Message{Role: provider.RoleUser, Content: "more"})
	}
	f.fail = false
	a.Run(context.Background(), "three")
	if f.summaries != 2 || !strings.Contains(f.seen[len(f.seen)-1][1].Content, "NOTES 2") {
		t.Fatalf("summaries=%d", f.summaries)
	}
}

func TestASpentBudgetSkipsTheSummaryInsteadOfFailing(t *testing.T) {
	f := &compactFake{}
	a := compactAgent(f, 40_000)
	a.BeforeModel = func(context.Context) error { return errors.New("the budget is spent") }
	a.Restore(pairs(12, 5000))
	if _, err := a.Run(context.Background(), "one"); err == nil {
		t.Fatal("the step itself should still be refused by the budget")
	}
	if f.summaries != 0 {
		t.Fatalf("a summary was made past the budget: %d", f.summaries)
	}
}

func TestSummarizingCanBeOffAndARestoreForgetsTheSummary(t *testing.T) {
	f := &compactFake{}
	a := compactAgent(f, 0)
	a.Restore(pairs(12, 5000))
	a.Run(context.Background(), "one")
	if f.summaries != 0 || len(f.seen[0]) != 26 {
		t.Fatalf("it was off, but summaries=%d sent=%d", f.summaries, len(f.seen[0]))
	}
	a.CompactAt = 40_000
	a.Run(context.Background(), "two")
	if f.summaries != 1 {
		t.Fatalf("%d", f.summaries)
	}
	a.Restore(pairs(2, 100))
	a.CompactAt = 0
	a.Run(context.Background(), "three")
	for _, m := range f.seen[len(f.seen)-1] {
		if strings.Contains(m.Content, "NOTES") {
			t.Fatal("a summary of a conversation that was replaced is still being sent")
		}
	}
}

// toolLoop is a model that calls a tool steps times, each result being size characters, and then answers.
type toolLoop struct {
	compactFake
	steps int
}

func (f *toolLoop) Chat(ctx context.Context, req provider.Request) (provider.Message, error) {
	if len(req.Messages) > 0 && strings.HasPrefix(req.Messages[0].Content, "You condense") {
		return f.compactFake.Chat(ctx, req)
	}
	f.seen = append(f.seen, append([]provider.Message(nil), req.Messages...))
	if f.steps == 0 {
		return provider.Message{Role: provider.RoleAssistant, Content: "finished"}, nil
	}
	f.steps--
	return provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: fmt.Sprint("c", f.steps), Name: "read_file", Arguments: `{"path":"x"}`}}}, nil
}

// One request followed by many tool steps is shortened too, and the request is still sent word for word.
func TestALongTaskWithManyToolStepsIsSummarizedAndKeepsItsRequest(t *testing.T) {
	f := &toolLoop{steps: 30}
	a := compactAgent(f, 20_000)
	a.Tools.Register(toolStub("read_file", strings.Repeat("r", 3_000)))
	ask := "Go through every file and list the TODOs " + strings.Repeat("please ", 5)
	if _, err := a.Run(context.Background(), ask); err != nil {
		t.Fatal(err)
	}
	if f.summaries == 0 {
		t.Fatal("a long task was never summarized")
	}
	last := f.seen[len(f.seen)-1]
	if sizeOf(last) > 2*20_000 {
		t.Fatalf("what was sent kept growing: %d characters", sizeOf(last))
	}
	note := last[1]
	if note.Role != provider.RoleUser || !strings.HasPrefix(note.Content, summaryNote) || !strings.HasSuffix(note.Content, askNote+ask) {
		t.Fatalf("the note and the request word for word: %q", note.Content)
	}
	for i, m := range last[2:] {
		if m.Role == provider.RoleTool && (i == 0 || last[2+i-1].Role != provider.RoleAssistant && last[2+i-1].Role != provider.RoleTool) {
			t.Fatalf("a tool answer was sent without its call at %d", i)
		}
	}
	if got := a.Transcript(); got[0].Content != ask || len(got) != 1+2*30+1 {
		t.Fatalf("the stored conversation stays whole: %d messages", len(got))
	}
}

func toolStub(name, result string) tool.Tool {
	return tool.Tool{Name: name, Schema: []byte(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (string, error) { return result, nil }}
}
