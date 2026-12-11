package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"talaria/internal/app"
	"talaria/internal/cron"
	"talaria/internal/execenv"
	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/project"
)

// An answer owed in a project's chat starts whatever the hour, once, when the project has room and is open; one owed by
// a staff member who is paused is let go.
func TestChatAnswersStartWhenThereIsRoom(t *testing.T) {
	r := newDayRig(t)
	mia, _ := r.agents.Member(r.p.ID, "Mia")
	ola, _ := r.agents.Member(r.p.ID, "Ola")
	if _, err := r.w.projects.Post(r.p, r.agents.Team(r.p.ID), mia.ID, "How is it going?"); err != nil {
		t.Fatal(err)
	}
	r.open = false
	if got := r.at(22, 0); len(got) != 0 {
		t.Fatalf("answered past the budget: %v", got)
	}
	r.open = true
	r.w.last = time.Time{}
	r.w.tick(&ctlStub{runs: []cron.RunInfo{{Kind: cron.KindTask}, {Kind: cron.KindTask}}}, time.Date(2026, 12, 14, 22, 0, 0, 0, time.Local))
	if jobs, _ := r.jobs.List(); len(jobs) != 0 {
		t.Fatal("answered while the project was full")
	}
	if got := r.at(22, 1); !slices.Equal(got, []string{"Mia:chat"}) { // at night, outside its hours
		t.Fatalf("the answer did not start: %v", got)
	}
	if got := r.at(22, 2); len(got) != 1 {
		t.Fatalf("started twice: %v", got)
	}
	r.w.projects.Post(r.p, r.agents.Team(r.p.ID), ola.ID, "And you?")
	r.agents.SetPaused(ola.ID, true)
	if got := r.at(22, 3); len(got) != 1 {
		t.Fatalf("a paused staff member answered: %v", got)
	}
	if w, _ := r.w.projects.ChatWaits(r.p.ID); len(w) != 0 {
		t.Fatalf("a paused staff member's owed answer should be let go: %+v", w)
	}
}

// A chat session answers from the project, its reply goes into the chat, and the person is told.
func TestAChatSessionPostsItsAnswer(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "Half done: the hero is next."}
	db := filepath.Join(home, "sessions.db")
	projects := &project.Store{Path: db}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Projects: projects, Cards: &kanban.Store{Path: db}})
	t.Cleanup(rt.Close)
	p, _ := projects.Add(project.Project{Name: "Acme", Brief: "Shoes.", SpendPerDay: 2})
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	mia, _ := agents.Save(persona.Agent{Project: p.ID, Role: "Marketer", Name: "Mia", Instructions: "You market."})
	projects.Instruct(p.ID, []string{mia.ID}, false, "Lagos first.")
	projects.Post(p, agents.Team(p.ID), "", "Where are we on the landing page?")
	var told []string
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents, notify: func(title, body, _ string) { told = append(told, title+": "+body) }}
	job := cron.Job{ID: "jc", Kind: cron.KindTask, Prompt: "(written when it runs)", Gateway: "web", ChatID: p.ChatID, Agent: "Mia", Session: project.SessionChat}
	if _, err := r.run(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	user, tools := model.user[0], strings.Join(model.tools[0], ",")
	if !strings.Contains(user, "Where are we on the landing page?") || strings.Contains(user, "Instructions from the person") {
		t.Fatalf("the chat prompt: %s", user)
	}
	if !strings.Contains(tools, "plan_add") || strings.Contains(tools, "plan_set") || strings.Contains(tools, "report_write") {
		t.Fatalf("tools: %s", tools)
	}
	entries, _ := projects.Chat(p.ID, 0)
	last := entries[len(entries)-1]
	if last.Kind != project.EntryAnswer || last.Who != "Mia" || !strings.Contains(last.Text, "hero is next") {
		t.Fatalf("the answer should be in the chat: %+v", last)
	}
	if len(told) != 1 || !strings.Contains(told[0], "Mia answered") {
		t.Fatalf("the person should be told: %v", told)
	}
	if m, _ := projects.Messages(p.ID, 10); len(m) == 0 || m[0].Read {
		t.Fatal("the instruction should still wait for Mia's next work session")
	}
}

// A request allowed while its project is paused, or past its limit, waits, allowed, until the project opens again: it
// is not started only to be refused, which left it marked as running for good.
func TestAnAllowedRequestWaitsForAPausedProject(t *testing.T) {
	r := newDayRig(t)
	mia, _ := r.agents.Member(r.p.ID, "Mia")
	act, _, err := r.w.projects.Ask(project.Action{Project: r.p.ID, Agent: mia.ID, Who: "Mia", Tool: "social_post", Args: `{"site":"x","text":"hi"}`})
	if err != nil {
		t.Fatal(err)
	}
	r.w.projects.Settle(r.p.ID, act.ID, project.ActionPending, project.ActionAllowed, "")
	r.w.projects.Update(r.p.ID, func(p *project.Project) { p.Status = project.Paused })
	if got := r.at(22, 0); len(got) != 0 {
		t.Fatalf("started in a paused project: %v", got)
	}
	r.w.projects.Update(r.p.ID, func(p *project.Project) { p.Status = project.Active })
	r.open = false
	if got := r.at(22, 1); len(got) != 0 {
		t.Fatalf("started past the limit: %v", got)
	}
	if a, _ := r.w.projects.ActionOf(r.p.ID, act.ID); a.Status != project.ActionAllowed {
		t.Fatalf("it should still wait, allowed: %s", a.Status)
	}
	r.open = true
	if got := r.at(22, 2); !slices.Equal(got, []string{"Mia:action"}) {
		t.Fatalf("it did not start once open: %v", got)
	}
}

// A request's run that finds its project paused puts it back to wait, allowed.
func TestAnActionRunInAPausedProjectGoesBackToWaiting(t *testing.T) {
	home := t.TempDir()
	db := filepath.Join(home, "sessions.db")
	projects := &project.Store{Path: db}
	rt := app.Open(app.Config{Home: home, Provider: &spy{}, Model: "m", Env: execenv.Local{}, Projects: projects, Cards: &kanban.Store{Path: db}})
	t.Cleanup(rt.Close)
	p, _ := projects.Add(project.Project{Name: "Acme", Brief: "Shoes.", SpendPerDay: 2})
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	mia, _ := agents.Save(persona.Agent{Project: p.ID, Role: "Marketer", Name: "Mia", Instructions: "You market."})
	act, _, _ := projects.Ask(project.Action{Project: p.ID, Agent: mia.ID, Who: "Mia", Tool: "social_post", Args: `{"site":"x","text":"hi"}`})
	projects.Settle(p.ID, act.ID, project.ActionPending, project.ActionRunning, "")
	projects.Update(p.ID, func(q *project.Project) { q.Status = project.Paused })
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents}
	if _, err := r.run(context.Background(), cron.Job{ID: "ja", Kind: cron.KindTask, Gateway: "web", ChatID: p.ChatID, Agent: "Mia", Session: project.SessionAction, Action: act.ID}); err == nil {
		t.Fatal("it should not run")
	}
	if a, _ := projects.ActionOf(p.ID, act.ID); a.Status != project.ActionAllowed {
		t.Fatalf("%s", a.Status)
	}
}
