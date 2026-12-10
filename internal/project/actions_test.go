package project

import (
	"strings"
	"testing"
	"time"

	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/tool"
)

func TestARequestIsKeptOnceAndAnsweredOnce(t *testing.T) {
	s := testStore(t)
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	s.Now = func() time.Time { return now }
	a := Action{Project: "p1", Agent: "a1", Who: "Mia", Tool: "send_mail", Args: `{"to":"x"}`, Shown: "Send a mail to x"}
	kept, dup, err := s.Ask(a)
	if err != nil || dup || kept.ID == 0 || kept.Status != ActionPending {
		t.Fatalf("%+v %v %v", kept, dup, err)
	}
	if again, dup, _ := s.Ask(a); !dup || again.ID != kept.ID {
		t.Fatal("the same request was kept twice")
	}
	if ok, _ := s.Settle("p1", kept.ID, ActionPending, ActionAllowed, ""); !ok {
		t.Fatal("not allowed")
	}
	if ok, _ := s.Settle("p1", kept.ID, ActionPending, ActionRefused, ""); ok {
		t.Fatal("answered twice")
	}
	if al, _ := s.Allowed(); len(al) != 1 {
		t.Fatal("not waiting to run")
	}
	for i := 0; i < MaxPendingActions; i++ {
		b := a
		b.Args = strings.Repeat("y", i+1)
		if _, _, err := s.Ask(b); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, _, err := s.Ask(Action{Project: "p1", Agent: "a1", Tool: "x", Args: "z"}); err == nil {
		t.Fatal("no limit on what waits")
	}
	now = now.Add(ActionWait + time.Minute)
	exp, _ := s.Expire(now)
	if len(exp) != MaxPendingActions {
		t.Fatalf("expired %d", len(exp))
	}
	list, _ := s.Actions("p1")
	if len(list) == 0 || list[0].Status != ActionAllowed {
		t.Fatalf("an allowed request should come first: %+v", list[0])
	}
}

func TestStaffHandWorkOnWithinLimits(t *testing.T) {
	w, _ := workdayRig(t, false)
	w.Team = []persona.Agent{w.Agent, {ID: "a2", Name: "Ola", Role: "Writer", Project: w.Project.ID}}
	first, _ := w.Cards.Add(Gateway, w.Project.ChatID, kanban.Card{Title: "List shops", Agent: "Mia"})
	w.Card = first.ID
	r := tool.NewRegistry()
	RegisterWorkday(r, w, "")
	if _, err := call(t, r, "card_handoff", `{"to":"Nobody","title":"x","detail":"y"}`); err == nil {
		t.Fatal("handed to someone not on the staff")
	}
	if _, err := call(t, r, "card_handoff", `{"to":"Ola","title":"Write to them","detail":"y"}`); err != nil {
		t.Fatal(err)
	}
	cards, _ := w.Cards.List(Gateway, w.Project.ChatID)
	got := cards[len(cards)-1]
	if got.Agent != "Ola" || got.By != "Mia" || got.From != first.ID || !got.Proposed || len(got.After) != 1 || got.After[0] != first.ID || got.AllowRisky {
		t.Fatalf("%+v", got)
	}
	call(t, r, "card_handoff", `{"to":"Ola","title":"2","detail":"y"}`)
	call(t, r, "card_handoff", `{"to":"Ola","title":"3","detail":"y"}`)
	if _, err := call(t, r, "card_handoff", `{"to":"Ola","title":"4","detail":"y"}`); err == nil {
		t.Fatal("more than three from one card")
	}
	// A line of handed-on work stops at its depth.
	prev := first.ID
	for i := 0; i < MaxHandoffDepth; i++ {
		c, _ := w.Cards.Add(Gateway, w.Project.ChatID, kanban.Card{Title: "step", Agent: "Ola", From: prev})
		prev = c.ID
	}
	w.Card = prev
	r = tool.NewRegistry()
	RegisterWorkday(r, w, "")
	if _, err := call(t, r, "card_handoff", `{"to":"Mia","title":"deeper","detail":"y"}`); err == nil {
		t.Fatal("a line of handoffs grew without end")
	}
	if j, _ := w.Store.Journal(w.Project.ID, "a1", 1); len(j) == 0 || j[len(j)-1].Kind != EntryHandoff {
		t.Fatal("not in the journal")
	}
}

func TestALeadPlansCardsForTheOthers(t *testing.T) {
	w, _ := workdayRig(t, false)
	w.Team = []persona.Agent{w.Agent, {ID: "a2", Name: "Ola", Role: "Writer", Project: w.Project.ID}}
	r := tool.NewRegistry()
	RegisterWorkday(r, w, SessionPlan)
	if _, err := call(t, r, "plan_set", `{"why":"x","cards":[{"title":"a","detail":"b","for":"Ola"}]}`); err == nil {
		t.Fatal("someone who does not lead planned for others")
	}
	w.Project.Lead = "a1"
	if p, _ := w.PlanPrompt(); !strings.Contains(p, "You lead this project's staff") || !strings.Contains(p, "Ola (Writer)") {
		t.Fatal(p)
	}
	r = tool.NewRegistry()
	RegisterWorkday(r, w, SessionPlan)
	if _, err := call(t, r, "plan_set", `{"why":"x","cards":[{"title":"Mine","detail":"b"},{"title":"For Ola","detail":"b","for":"Ola","after":[1]}]}`); err != nil {
		t.Fatal(err)
	}
	cards, _ := w.Cards.List(Gateway, w.Project.ChatID)
	if len(cards) != 2 || cards[1].Agent != "Ola" || cards[1].By != "Mia" || !cards[1].Proposed {
		t.Fatalf("%+v", cards)
	}
	if n, _ := Approve(w.Store, w.Cards, w.Project, w.Agent, w.Day); n != 1 {
		t.Fatal("the lead's approval took its staff's cards too")
	}
}
