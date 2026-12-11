package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"talaria/internal/provider"
	"talaria/internal/tool"
)

// The chat's history can be read while a reply is being written, and a conversation put in while a run is still
// finishing gets nothing of that run. Run with -race.
func TestHistoryCanBeReadAndReplacedWhileARunGoesOn(t *testing.T) {
	inTool, release := make(chan struct{}), make(chan struct{})
	reg := tool.NewRegistry()
	reg.Register(tool.Tool{Name: "slow", Schema: json.RawMessage(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (string, error) {
		close(inTool)
		<-release
		return "slow result", nil
	}})
	p := &scripted{replies: []provider.Message{
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "slow", Arguments: "{}"}}},
		{Role: provider.RoleAssistant, Content: "done with the old one"},
	}}
	a := &Agent{Provider: p, Model: "test", Tools: reg, System: "sys"}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.Run(context.Background(), "old question")
	}()
	<-inTool
	var readers sync.WaitGroup
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for range 100 {
				a.Transcript()
			}
		}()
	}
	a.Restore([]provider.Message{{Role: provider.RoleUser, Content: "other conversation"}, {Role: provider.RoleAssistant, Content: "its answer"}})
	close(release)
	wg.Wait()
	readers.Wait()
	got := a.Transcript()
	if len(got) != 2 || got[0].Content != "other conversation" || got[1].Content != "its answer" {
		t.Fatalf("the old run's tool result and reply landed in the conversation put in: %+v", got)
	}
	// The next run carries on in the conversation put in.
	p.replies = append(p.replies, provider.Message{Role: provider.RoleAssistant, Content: "new answer"})
	if _, err := a.Run(context.Background(), "next"); err != nil {
		t.Fatal(err)
	}
	if got := a.Transcript(); len(got) != 4 || got[3].Content != "new answer" {
		t.Fatalf("%+v", got)
	}
}
