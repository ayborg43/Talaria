package kanban

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"talaria/internal/tool"
)

// The person's own chat names a project to put a card on its board, where the project's staff (not saved agents)
// can do it; without the project, a staff member's name is refused with a hint to give it.
func TestToolsReachAProjectsBoard(t *testing.T) {
	tr := newToolRig(t, true, "Solar")
	reg := tool.NewRegistry()
	RegisterTools(reg, Binding{
		Store: tr.cards, Gateway: "web", ChatID: 1, Create: true,
		Agents:       func() []string { return []string{"Solar"} },
		ProjectNames: func() []string { return []string{"Acme"} },
		Projects: func(name string) (Board, error) {
			if !strings.EqualFold(name, "acme") {
				return Board{}, errors.New("there is no project " + name)
			}
			return Board{Gateway: "web", ChatID: 1_000_001, Name: "Acme", Agents: []string{"Tolu", "Kunle"}}, nil
		},
	})
	call := func(name, args string) (string, error) {
		tl, _ := reg.Get(name)
		return tl.Run(context.Background(), json.RawMessage(args))
	}
	if _, err := call("kanban_add", `{"title":"Draft landing copy","agent":"Tolu"}`); err == nil || !strings.Contains(err.Error(), "give project") {
		t.Fatalf("a staff name on the own board should be refused with a hint, got %v", err)
	}
	out, err := call("kanban_add", `{"title":"Draft landing copy","agent":"tolu","project":"Acme"}`)
	if err != nil || !strings.Contains(out, `project "Acme"`) {
		t.Fatalf("add to project board: %q %v", out, err)
	}
	cards, _ := tr.cards.List("web", 1_000_001)
	if len(cards) != 1 || cards[0].Agent != "Tolu" {
		t.Fatalf("the card should be on the project's board for Tolu: %+v", cards)
	}
	if own, _ := tr.cards.List("web", 1); len(own) != 0 {
		t.Fatalf("nothing should land on the own board: %+v", own)
	}
	if _, err := call("kanban_move", `{"id":"`+cards[0].ID+`","column":"backlog","agent":"Solar","project":"Acme"}`); err != nil {
		t.Fatalf("moving within the project board: %v", err)
	}
	if _, err := call("kanban_move", `{"id":"`+cards[0].ID+`","column":"ready","agent":"Solar","project":"Acme"}`); err == nil || !strings.Contains(err.Error(), "no staff member") {
		t.Fatalf("a saved agent is not on the project's staff: %v", err)
	}
	list, _ := call("kanban_list", `{"project":"acme"}`)
	if !strings.Contains(list, "Draft landing copy") {
		t.Fatalf("list of the project board: %q", list)
	}
	if _, err := call("kanban_add", `{"title":"x","project":"Nope"}`); err == nil {
		t.Fatal("an unknown project should be refused")
	}
	tl, _ := reg.Get("kanban_add")
	if d := tl.Describe(json.RawMessage(`{"title":"Go","column":"ready","agent":"Tolu","project":"Acme"}`)); !strings.Contains(d, `project "Acme"`) {
		t.Fatalf("the approval should say which board: %q", d)
	}
	var schema map[string]any
	if err := json.Unmarshal(tl.Schema, &schema); err != nil {
		t.Fatalf("schema with project: %v", err)
	}
}
