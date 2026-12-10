package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"talaria/internal/app"
	"talaria/internal/cron"
	"talaria/internal/execenv"
	"talaria/internal/kanban"
	"talaria/internal/memory"
	"talaria/internal/persona"
	"talaria/internal/project"
	"talaria/internal/provider"
)

type ctlStub struct{ runs []cron.RunInfo }

func (c *ctlStub) Wake()                             {}
func (c *ctlStub) Runs(string, int64) []cron.RunInfo { return c.runs }
func (c *ctlStub) Cancel(string, int64, string) bool { return false }

type dayRig struct {
	w      *workday
	p      project.Project
	agents *persona.Store
	jobs   *cron.Store
	open   bool
}

func newDayRig(t *testing.T) *dayRig {
	t.Helper()
	dir := t.TempDir()
	projects := &project.Store{Path: filepath.Join(dir, "sessions.db")}
	p, err := projects.Add(project.Project{Name: "Acme", SpendPerDay: 3, Hours: persona.Hours{Start: "09:00", End: "17:00", Weekends: false}})
	if err != nil {
		t.Fatal(err)
	}
	r := &dayRig{p: p, agents: &persona.Store{Path: filepath.Join(dir, "agents.json")}, jobs: &cron.Store{Path: filepath.Join(dir, "jobs.json")}, open: true}
	for _, n := range []string{"Mia", "Ola"} {
		if _, err := r.agents.Save(persona.Agent{Project: p.ID, Role: "Staff", Name: n, Instructions: "work"}); err != nil {
			t.Fatal(err)
		}
	}
	r.w = &workday{projects: projects, agents: r.agents, jobs: r.jobs, open: func(project.Project) bool { return r.open }}
	return r
}

// at runs the clock at a time on Monday 14 December 2026, and says which sessions were started.
func (r *dayRig) at(hh, mm int) []string {
	r.w.last = time.Time{}
	r.w.tick(&ctlStub{}, time.Date(2026, 12, 14, hh, mm, 0, 0, time.Local))
	jobs, _ := r.jobs.List()
	var out []string
	for _, j := range jobs {
		out = append(out, j.Agent+":"+j.Session)
	}
	return out
}

func TestTheWorkdayPlansAtTheStartAndReportsAtTheEnd(t *testing.T) {
	r := newDayRig(t)
	if got := r.at(8, 59); len(got) != 0 {
		t.Fatalf("before hours: %v", got)
	}
	if got := r.at(9, 0); !slices.Equal(got, []string{"Mia:plan"}) {
		t.Fatalf("at nine only the first plans: %v", got)
	}
	if got := r.at(9, 3); !slices.Equal(got, []string{"Mia:plan", "Ola:plan"}) {
		t.Fatalf("the second plans a few minutes later: %v", got)
	}
	if got := r.at(10, 0); len(got) != 2 {
		t.Fatalf("a day was planned twice: %v", got)
	}
	// Only an approved plan is reported on, once, at the end of the day.
	mia, _ := r.agents.Member(r.p.ID, "Mia")
	r.w.projects.SetPlan(r.p.ID, mia.ID, "2026-12-14", project.PlanApproved, "")
	if got := r.at(16, 0); len(got) != 2 {
		t.Fatalf("reported before the end: %v", got)
	}
	if got := r.at(17, 0); !slices.Contains(got, "Mia:report") || slices.Contains(got, "Ola:report") {
		t.Fatalf("at five: %v", got)
	}
	if got := r.at(17, 5); len(got) != 3 {
		t.Fatalf("reported twice: %v", got)
	}
}

func TestNoWorkdayOutsideHoursOrBudgetOrWhilePaused(t *testing.T) {
	r := newDayRig(t)
	r.w.last = time.Time{}
	r.w.tick(&ctlStub{}, time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)) // a Saturday, and weekends are off
	r.open = false
	if got := r.at(10, 0); len(got) != 0 {
		t.Fatalf("worked on a weekend or past its budget: %v", got)
	}
	r.open = true
	mia, _ := r.agents.Member(r.p.ID, "Mia")
	r.agents.SetPaused(mia.ID, true)
	if got := r.at(10, 0); !slices.Equal(got, []string{"Ola:plan"}) {
		t.Fatalf("a paused staff member planned: %v", got)
	}
	// A project with as many tasks running as it allows starts nothing, and tries again later.
	r2 := newDayRig(t)
	r2.w.tick(&ctlStub{runs: []cron.RunInfo{{Kind: cron.KindTask}, {Kind: cron.KindTask}}}, time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local))
	if jobs, _ := r2.jobs.List(); len(jobs) != 0 {
		t.Fatal("started while the project was full")
	}
	if got := r2.at(10, 1); len(got) != 2 {
		t.Fatalf("did not try again: %v", got)
	}
}

func TestAPlanSessionWorksFromTheProjectAlone(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "Planned."}
	db := filepath.Join(home, "sessions.db")
	projects := &project.Store{Path: db}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Projects: projects, Cards: &kanban.Store{Path: db}})
	t.Cleanup(rt.Close)
	rt.Notes().Add(memory.User, "PERSONAL SECRET NOTE", "test")
	p, _ := projects.Add(project.Project{Name: "Acme", Brief: "Shoes.", SpendPerDay: 2})
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	mia, _ := agents.Save(persona.Agent{Project: p.ID, Role: "Marketer", Name: "Mia", Instructions: "You market."})
	projects.Instruct(p.ID, []string{mia.ID}, false, "Lagos first.")
	projects.AddNote(p.ID, "", "Prices are in naira.")
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents}
	job := cron.Job{ID: "jp", Kind: cron.KindTask, Prompt: "(written when it runs)", Gateway: "web", ChatID: p.ChatID, Agent: "Mia", Session: project.SessionPlan}
	if _, err := r.run(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	sys, user, tools := model.system[0], model.user[0], strings.Join(model.tools[0], ",")
	if strings.Contains(sys, "PERSONAL SECRET NOTE") || strings.Contains(tools, "memory") || strings.Contains(tools, "session_search") {
		t.Fatalf("a project's staff saw the person's notes: %s", tools)
	}
	if !strings.Contains(tools, "plan_set") || !strings.Contains(tools, "note_mine") || strings.Contains(tools, "report_write") {
		t.Fatalf("tools: %s", tools)
	}
	if !strings.HasPrefix(user, "Instructions from the person") || !strings.Contains(user, "Lagos first.") || !strings.Contains(user, "Prices are in naira.") || !strings.Contains(user, "plan_set") {
		t.Fatalf("the plan prompt: %s", user)
	}
	// A plan session is only for a project's staff.
	if _, err := r.run(context.Background(), cron.Job{ID: "jx", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: 1, Session: project.SessionPlan}); err == nil {
		t.Fatal("a plan session ran outside a project")
	}
	// The person's own chat still has its notes.
	if _, err := r.run(context.Background(), cron.Job{ID: "jo", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: 1}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(model.system[len(model.system)-1], "PERSONAL SECRET NOTE") {
		t.Fatal("the person's own task lost its notes")
	}
}

func TestTheDigestHasALinePerBusyProject(t *testing.T) {
	r := newDayRig(t)
	cards := &kanban.Store{Path: r.w.projects.Path}
	now := time.Now()
	c, _ := cards.Add(project.Gateway, r.p.ChatID, kanban.Card{Title: "x", Agent: "Mia"})
	cards.Move(project.Gateway, r.p.ChatID, c.ID, kanban.Ready)
	cards.Claim(c.ID)
	cards.Finish(c.ID, "", "", "done")
	mia, _ := r.agents.Member(r.p.ID, "Mia")
	r.w.projects.SetPlan(r.p.ID, mia.ID, project.DayOf(now), project.PlanWaiting, "")
	r.w.projects.Log(r.p.ID, mia.ID, "Mia", project.EntryQuestion, "May I?")
	quiet, _ := r.w.projects.Add(project.Project{Name: "Quiet", SpendPerDay: 1})
	_ = quiet
	lines := projectLines(r.w.projects, r.agents, cards, func(string) float64 { return 1.2 })(now.Add(-time.Hour), now.Add(time.Minute))
	if len(lines) != 1 || lines[0] != "Acme: 1 card finished, Mia’s plan waits for you, 1 question for you, $1.20 spent today" {
		t.Fatalf("%q", lines)
	}
}

// writer asks once to write a file, then reports.
type writer struct {
	path  string
	calls int
}

func (w *writer) Chat(_ context.Context, req provider.Request) (provider.Message, error) {
	w.calls++
	for _, m := range req.Messages {
		if m.Role == provider.RoleTool {
			return provider.Message{Role: provider.RoleAssistant, Content: "Wrote what I could; the file waits for approval."}, nil
		}
	}
	args, _ := json.Marshal(map[string]string{"path": w.path, "content": "hello"})
	return provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "write_file", Arguments: string(args)}}}, nil
}

func TestAStaffTaskKeepsWhatNeedsApprovalThenItRunsExactly(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home) // the project's folder is under where its work runs
	model := &writer{path: "post.txt"}
	db := filepath.Join(home, "sessions.db")
	projects := &project.Store{Path: db}
	cards := &kanban.Store{Path: db}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Projects: projects, Cards: cards})
	t.Cleanup(rt.Close)
	p, _ := projects.Add(project.Project{Name: "Acme", SpendPerDay: 2})
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	mia, _ := agents.Save(persona.Agent{Project: p.ID, Role: "Writer", Name: "Mia", Instructions: "You write."})
	target := filepath.Join(home, p.Folder(), "post.txt")
	var told []string
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents, notify: func(title, _, _ string) { told = append(told, title) }}
	if _, err := r.run(context.Background(), cron.Job{ID: "j1", Kind: cron.KindTask, Prompt: "Write the post.", Gateway: "web", ChatID: p.ChatID, Agent: "Mia"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("it was written without approval")
	}
	acts, _ := projects.Actions(p.ID)
	if len(acts) != 1 || acts[0].Tool != "write_file" || acts[0].Status != project.ActionPending || acts[0].Who != "Mia" {
		t.Fatalf("%+v", acts)
	}
	if len(told) != 1 || !strings.Contains(told[0], "Mia needs your OK") {
		t.Fatalf("%v", told)
	}
	// Allowed: the call runs as kept, without a model.
	projects.Settle(p.ID, acts[0].ID, project.ActionPending, project.ActionRunning, "")
	before := model.calls
	if _, err := r.run(context.Background(), cron.Job{ID: "j2", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: p.ChatID, Agent: "Mia", Session: project.SessionAction, Action: acts[0].ID}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "hello" {
		t.Fatalf("%q %v", b, err)
	}
	if model.calls != before {
		t.Fatal("a model was asked to carry out an approved request")
	}
	if a, _ := projects.ActionOf(p.ID, acts[0].ID); a.Status != project.ActionDone {
		t.Fatalf("%+v", a)
	}
	if m, _ := projects.TakeUnread(p.ID, mia.ID); len(m) != 1 || !strings.Contains(m[0].Text, "carried out") {
		t.Fatalf("%+v", m)
	}
	// It runs once.
	if _, err := r.run(context.Background(), cron.Job{ID: "j3", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: p.ChatID, Agent: "Mia", Session: project.SessionAction, Action: acts[0].ID}); err == nil {
		t.Fatal("an approved request ran twice")
	}
}

func TestALeadPlansFirst(t *testing.T) {
	r := newDayRig(t)
	ola, _ := r.agents.Member(r.p.ID, "Ola")
	r.w.projects.Update(r.p.ID, func(p *project.Project) { p.Lead = ola.ID })
	if got := r.at(9, 0); !slices.Equal(got, []string{"Ola:plan"}) {
		t.Fatalf("the lead did not plan first: %v", got)
	}
	if got := r.at(9, 10); len(got) != 1 {
		t.Fatalf("the others planned before the lead's plan was set: %v", got)
	}
	r.w.projects.SetPlan(r.p.ID, ola.ID, "2026-12-14", project.PlanWaiting, "")
	if got := r.at(9, 11); !slices.Equal(got, []string{"Ola:plan", "Mia:plan"}) {
		t.Fatalf("%v", got)
	}
}
