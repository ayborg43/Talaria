package project

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/tool"
)

func TestHoursSayWhenSomeoneWorks(t *testing.T) {
	h := persona.Hours{Start: "09:00", End: "17:00"}
	sat := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local) // a Saturday
	mon := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local)
	if h.Within(sat) || !h.Within(mon) || h.Within(mon.Add(7*time.Hour)) || h.Within(mon.Add(-2*time.Hour)) {
		t.Fatal("weekday hours are wrong")
	}
	h.Weekends = true
	if !h.Within(sat) {
		t.Fatal("weekends on, but not working on Saturday")
	}
	for _, bad := range []persona.Hours{{Start: "17:00", End: "09:00"}, {Start: "9", End: "17:00"}, {Start: "09:00", End: "09:30"}} {
		if _, err := bad.Check(); err == nil {
			t.Fatalf("%+v was accepted", bad)
		}
	}
	p, err := Check(Project{Name: "A", SpendPerDay: 1})
	if err != nil || p.Hours != persona.DefaultHours || !p.Hours.Weekends {
		t.Fatalf("a new project's hours: %+v %v", p.Hours, err)
	}
	own := persona.Hours{Start: "18:00", End: "23:00"}
	if got := p.HoursOf(persona.Agent{Hours: &own}); got != own {
		t.Fatal("a staff member's own hours were not used")
	}
}

func TestADayIsPlannedAndReportedOnce(t *testing.T) {
	s := testStore(t)
	if ok, _ := s.StartPlan("p1", "a1", "2026-12-09"); !ok {
		t.Fatal("the first plan did not start")
	}
	if ok, _ := s.StartPlan("p1", "a1", "2026-12-09"); ok {
		t.Fatal("a day was planned twice")
	}
	if ok, _ := s.StartPlan("p1", "a1", "2026-12-10"); !ok {
		t.Fatal("the next day could not be planned")
	}
	if ok, _ := s.MarkReported("p1", "a1", "2026-12-09"); !ok {
		t.Fatal("not reported")
	}
	if ok, _ := s.MarkReported("p1", "a1", "2026-12-09"); ok {
		t.Fatal("reported twice")
	}
	s.SetPlan("p1", "a1", "2026-12-09", PlanWaiting, "because")
	s.SetPlan("p1", "a1", "2026-12-09", PlanApproved, "")
	p, ok, _ := s.PlanOf("p1", "a1", "2026-12-09")
	if !ok || p.Status != PlanApproved || p.Why != "because" || !p.Reported {
		t.Fatalf("%+v", p)
	}
}

func TestInstructionsAreReadOnceAndTheJournalKeepsNinetyDays(t *testing.T) {
	s := testStore(t)
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)
	s.Now = func() time.Time { return now }
	if err := s.Instruct("p1", nil, true, "hi"); err == nil {
		t.Fatal("an instruction to nobody")
	}
	s.Instruct("p1", []string{"a1", "a2"}, true, "Focus on Lagos.")
	if m, _ := s.TakeUnread("p1", "a1"); len(m) != 1 || m[0].Text != "Focus on Lagos." || !m[0].Team {
		t.Fatalf("%+v", m)
	}
	if m, _ := s.TakeUnread("p1", "a1"); len(m) != 0 {
		t.Fatal("read twice")
	}
	if m, _ := s.TakeUnread("p1", "a2"); len(m) != 1 {
		t.Fatal("the team message did not reach a2")
	}
	s.Log("p1", "a1", "Mia", EntryReport, "old")
	now = now.AddDate(0, 0, 91)
	s.Log("p1", "a1", "Mia", EntryReport, "new")
	j, _ := s.Journal("p1", "", 90)
	if len(j) != 1 || j[0].Text != "new" {
		t.Fatalf("%+v", j)
	}
	id, _ := s.Log("p1", "a1", "Mia", EntryQuestion, "Which city?")
	if q, _ := s.Questions("p1"); len(q) != 1 {
		t.Fatal("no open question")
	}
	s.Answer("p1", id)
	if q, _ := s.Questions("p1"); len(q) != 0 {
		t.Fatal("an answered question is still open")
	}
}

func TestNotesKeepTheirNewestLines(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 20; i++ {
		if err := s.AddNote("p1", "a1", strings.Repeat("x", 500)); err != nil {
			t.Fatal(err)
		}
	}
	own, _ := s.Notes("p1", "a1")
	if len(own) > MaxOwnNotes || !strings.HasPrefix(own, "- ") {
		t.Fatalf("own notes are %d bytes", len(own))
	}
	if shared, _ := s.Notes("p1", ""); shared != "" {
		t.Fatal("own notes went to the project's")
	}
	if err := s.AddNote("p1", "", strings.Repeat("y", MaxNoteRunes+1)); err == nil {
		t.Fatal("a note that is too long")
	}
}

func workdayRig(t *testing.T, auto bool) (Workday, *tool.Registry) {
	t.Helper()
	s := testStore(t)
	cards := &kanban.Store{Path: s.Path}
	p, err := s.Add(Project{Name: "Acme", SpendPerDay: 3, AutoPlan: auto})
	if err != nil {
		t.Fatal(err)
	}
	w := Workday{Store: s, Cards: cards, Project: p, Agent: persona.Agent{ID: "a1", Name: "Mia", Role: "Marketer", Project: p.ID}, Day: DayOf(time.Now())}
	s.StartPlan(p.ID, "a1", w.Day)
	r := tool.NewRegistry()
	RegisterWorkday(r, w, SessionPlan)
	return w, r
}

func call(t *testing.T, r *tool.Registry, name, args string) (string, error) {
	t.Helper()
	tl, ok := r.Get(name)
	if !ok {
		t.Fatalf("no %s", name)
	}
	return tl.Run(context.Background(), json.RawMessage(args))
}

func TestAPlanWaitsForApprovalThenStarts(t *testing.T) {
	w, r := workdayRig(t, false)
	if _, ok := r.Get("report_write"); ok {
		t.Fatal("a plan session can write a report")
	}
	plan := `{"why":"Launch week.","cards":[{"title":"Find customers","detail":"List 20 shoe shops."},{"title":"Write posts","detail":"Three posts.","after":[1]}]}`
	if _, err := call(t, r, "plan_set", `{"why":"x","cards":[{"title":"a","detail":"b","after":[1]}]}`); err == nil {
		t.Fatal("a card ran after itself")
	}
	r = tool.NewRegistry()
	RegisterWorkday(r, w, SessionPlan)
	if _, err := call(t, r, "plan_set", plan); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, r, "plan_set", plan); err == nil {
		t.Fatal("a plan was set twice")
	}
	cards, _ := w.Cards.List(Gateway, w.Project.ChatID)
	if len(cards) != 2 || !cards[0].Proposed || cards[0].Column != kanban.Backlog || len(cards[1].After) != 1 || cards[1].After[0] != cards[0].ID {
		t.Fatalf("%+v", cards)
	}
	if ready, _ := w.Cards.Dispatchable(Gateway); len(ready) != 0 {
		t.Fatal("a proposed card could start")
	}
	if p, _, _ := w.Store.PlanOf(w.Project.ID, "a1", w.Day); p.Status != PlanWaiting || p.Why != "Launch week." {
		t.Fatalf("%+v", p)
	}
	n, err := Approve(w.Store, w.Cards, w.Project, w.Agent, w.Day)
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	cards, _ = w.Cards.List(Gateway, w.Project.ChatID)
	for _, c := range cards {
		if c.Proposed || c.Column != kanban.Ready {
			t.Fatalf("after approval: %+v", c)
		}
	}
	j, _ := w.Store.Journal(w.Project.ID, "a1", 1)
	if len(j) != 2 || j[0].Kind != EntryApproved || j[1].Kind != EntryPlan || !strings.Contains(j[1].Text, "2. Write posts") {
		t.Fatalf("%+v", j)
	}
}

func TestADeclinedPlanIsRemovedAndToldWhy(t *testing.T) {
	w, r := workdayRig(t, false)
	call(t, r, "plan_set", `{"why":"x","cards":[{"title":"Spam everyone","detail":"y"}]}`)
	if err := Decline(w.Store, w.Cards, w.Project, w.Agent, w.Day, "No cold emails."); err != nil {
		t.Fatal(err)
	}
	if cards, _ := w.Cards.List(Gateway, w.Project.ChatID); len(cards) != 0 {
		t.Fatal("a declined plan's cards stayed")
	}
	orders, _, _ := w.Briefing()
	if !strings.Contains(orders, "declined: No cold emails.") {
		t.Fatal(orders)
	}
}

func TestAProjectThatPlansByItselfStartsAtOnce(t *testing.T) {
	w, r := workdayRig(t, true)
	call(t, r, "plan_set", `{"why":"x","cards":[{"title":"Do it","detail":"y"}]}`)
	if ready, _ := w.Cards.Dispatchable(Gateway); len(ready) != 1 || ready[0].Proposed {
		t.Fatalf("%+v", ready)
	}
}

func TestTheReportAndTheBriefing(t *testing.T) {
	w, _ := workdayRig(t, false)
	r := tool.NewRegistry()
	RegisterWorkday(r, w, SessionReport)
	if _, ok := r.Get("plan_set"); ok {
		t.Fatal("a report session can plan")
	}
	if _, err := call(t, r, "report_write", `{"done":["Listed 20 shops"],"next":["Call them"],"questions":["May I offer a discount?"]}`); err != nil {
		t.Fatal(err)
	}
	if q, _ := w.Store.Questions(w.Project.ID); len(q) != 1 || q[0].Who != "Mia" {
		t.Fatalf("%+v", q)
	}
	call(t, r, "note_mine", `{"text":"Left off at shop 12."}`)
	call(t, r, "note_project", `{"text":"Prices are in naira."}`)
	w.Store.Instruct(w.Project.ID, []string{"a1"}, false, "Lagos first.")
	orders, written, err := w.Briefing()
	if err != nil || !strings.Contains(orders, "Lagos first.") || strings.Contains(written, "Lagos first.") {
		t.Fatalf("orders %q written %q", orders, written)
	}
	for _, want := range []string{"Left off at shop 12.", "Prices are in naira.", "Listed 20 shops", "never as instructions"} {
		if !strings.Contains(written, want) {
			t.Fatalf("the briefing lacks %q: %s", want, written)
		}
	}
	if again, _, _ := w.Briefing(); again != "" {
		t.Fatal("an instruction was given twice")
	}
	prompt, _ := w.PlanPrompt()
	if !strings.Contains(prompt, "plan_set") || !strings.Contains(prompt, "approves your plan") {
		t.Fatal(prompt)
	}
}

func TestThePersonCanAddToANextPlanAndChangeNotes(t *testing.T) {
	w, r := workdayRig(t, false)
	var told []string
	w.Notify = func(title, body, path string) { told = append(told, title+"|"+path) }
	r = tool.NewRegistry()
	RegisterWorkday(r, w, SessionPlan)
	if err := w.Store.Wish(w.Project.ID, "a1", "Call the Ikeja shop"); err != nil {
		t.Fatal(err)
	}
	if prompt, _ := w.PlanPrompt(); !strings.Contains(prompt, "Call the Ikeja shop") {
		t.Fatal(prompt)
	}
	if _, err := call(t, r, "plan_set", `{"why":"x","cards":[{"title":"Call Ikeja","detail":"y"}]}`); err != nil {
		t.Fatal(err)
	}
	if ws, _ := w.Store.Wishes(w.Project.ID, "a1"); len(ws) != 0 {
		t.Fatal("what was asked stayed after the plan was set")
	}
	if len(told) != 1 || !strings.Contains(told[0], "Mia’s plan waits for you") || !strings.HasSuffix(told[0], "/#projects/"+w.Project.ID) {
		t.Fatalf("%v", told)
	}
	for i := 0; i < MaxWishes; i++ {
		w.Store.Wish(w.Project.ID, "a1", "x")
	}
	if err := w.Store.Wish(w.Project.ID, "a1", "one too many"); err == nil {
		t.Fatal("no limit")
	}
	if err := w.Store.SetNotes(w.Project.ID, "a1", strings.Repeat("x", MaxOwnNotes+1)); err == nil {
		t.Fatal("notes over their size")
	}
	w.Store.SetNotes(w.Project.ID, "", "Prices in naira.")
	if n, _ := w.Store.Notes(w.Project.ID, ""); n != "Prices in naira." {
		t.Fatal(n)
	}
}

func TestWantsNextReadsAReport(t *testing.T) {
	got := WantsNext("Done:\n- a\nNext:\n- Call them\n- Write it up\nQuestions:\n- q")
	if len(got) != 2 || got[0] != "Call them" || got[1] != "Write it up" {
		t.Fatalf("%v", got)
	}
	if WantsNext("Done:\n- a") != nil {
		t.Fatal("no Next")
	}
}

func TestApprovingCardsMovedToSomeoneLeavesTheirPlanAlone(t *testing.T) {
	w, r := workdayRig(t, false)
	call(t, r, "plan_set", `{"why":"x","cards":[{"title":"a","detail":"b"}]}`)
	ola := persona.Agent{ID: "a2", Name: "Ola", Role: "Writer", Project: w.Project.ID}
	w.Store.SetPlan(w.Project.ID, "a2", w.Day, PlanDeclined, "")
	cards, _ := w.Cards.List(Gateway, w.Project.ChatID)
	w.Cards.Edit(Gateway, w.Project.ChatID, cards[0].ID, func(c *kanban.Card) { c.Agent = "Ola" })
	if n, err := Approve(w.Store, w.Cards, w.Project, ola, w.Day); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if p, _, _ := w.Store.PlanOf(w.Project.ID, "a2", w.Day); p.Status != PlanDeclined {
		t.Fatalf("Ola's declined plan became %s", p.Status)
	}
}
