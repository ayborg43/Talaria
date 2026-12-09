package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/app"
	"talaria/internal/cron"
	"talaria/internal/execenv"
	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/project"
)

func TestACardsTaskWorksAsItsSavedAgent(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "three options"}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}})
	t.Cleanup(rt.Close)
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	if _, err := agents.Save(persona.Agent{Name: "Researcher", Instructions: "Always give exactly three options.", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents}

	reply, err := r.run(context.Background(), cron.Job{ID: "j1", Name: "Find flights", Kind: cron.KindTask, Prompt: "Card: find flights",
		Gateway: "web", ChatID: 1, Agent: "researcher", AllowRisky: true})
	if err != nil || reply != "three options" {
		t.Fatalf("reply %q, err %v", reply, err)
	}
	if len(model.system) != 1 || !strings.Contains(model.system[0], "Always give exactly three options.") || !strings.Contains(model.system[0], "Researcher") {
		t.Fatalf("the saved agent's instructions did not reach the model: %q", model.system)
	}
	if !strings.Contains(model.system[0], "look only") {
		t.Fatalf("a look-only agent was not told so: %q", model.system[0])
	}
}

func TestACardsTaskWithoutASavedAgentIsTheMainAgent(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "done"}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}})
	t.Cleanup(rt.Close)
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: &persona.Store{Path: filepath.Join(home, "agents.json")}}
	if _, err := r.run(context.Background(), cron.Job{ID: "j", Kind: cron.KindTask, Prompt: "p", Gateway: "web", ChatID: 1}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(model.system[0], "named agents") {
		t.Fatalf("an ordinary task was given a saved agent's role: %q", model.system[0])
	}
}

func TestACardsTaskWhoseAgentWasRemovedFailsInsteadOfRunningAsSomethingElse(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "x"}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}})
	t.Cleanup(rt.Close)
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: &persona.Store{Path: filepath.Join(home, "agents.json")}}
	_, err := r.run(context.Background(), cron.Job{ID: "j", Kind: cron.KindTask, Prompt: "p", Gateway: "web", ChatID: 1, Agent: "Gone"})
	if err == nil || !strings.Contains(err.Error(), "Gone") {
		t.Fatalf("err = %v", err)
	}
	if model.calls() != 0 {
		t.Fatal("the model was called for a card whose agent no longer exists")
	}
}

func TestACardsTaskIsHandedWhatEarlierCardsReported(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "written"}
	cards := &kanban.Store{Path: filepath.Join(home, "sessions.db")}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Cards: cards})
	t.Cleanup(rt.Close)
	a, _ := cards.Add("web", 1, kanban.Card{Title: "Research flights", Agent: kanban.Main, Column: kanban.Ready})
	b, _ := cards.Add("web", 1, kanban.Card{Title: "Write it up", Agent: kanban.Main, After: []string{a.ID}})
	cards.Claim(a.ID)
	cards.Finish(a.ID, "ja", "", "ABC 10:00 is cheapest")
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: &persona.Store{Path: filepath.Join(home, "agents.json")}}
	if _, err := r.run(context.Background(), cron.Job{ID: "jb", Kind: cron.KindTask, Prompt: "Card: write it up", Gateway: "web", ChatID: 1, Card: b.ID}); err != nil {
		t.Fatal(err)
	}
	if len(model.user) == 0 || !strings.Contains(model.user[0], "Card: write it up") || !strings.Contains(model.user[0], "ABC 10:00 is cheapest") {
		t.Fatalf("the task was not handed the earlier report: %q", model.user)
	}
}

func TestAProjectsTaskRunsInItsProject(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "done"}
	projects := &project.Store{Path: filepath.Join(home, "sessions.db")}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Projects: projects})
	t.Cleanup(rt.Close)
	p, err := projects.Add(project.Project{Name: "Acme", Brief: "We sell shoes online.", SpendPerDay: 2})
	if err != nil {
		t.Fatal(err)
	}
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: &persona.Store{Path: filepath.Join(home, "agents.json")}}
	job := cron.Job{ID: "jp", Kind: cron.KindTask, Prompt: "Card: find suppliers", Gateway: "web", ChatID: p.ChatID}
	if _, err := r.run(context.Background(), job); err != nil {
		t.Fatalf("a project's task did not run: %v", err)
	}
	if len(model.system) != 1 || !strings.Contains(model.system[0], `project "Acme"`) || !strings.Contains(model.system[0], "We sell shoes online.") {
		t.Fatalf("the task was not told its project: %q", model.system)
	}
	if strings.Contains(strings.Join(model.tools[0], ","), "project_create") {
		t.Fatal("a project's task may make projects")
	}
	// Another chat that is neither allowed nor a project is still dropped.
	if _, err := r.run(context.Background(), cron.Job{ID: "jx", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: p.ChatID + 1}); err != cron.ErrDrop {
		t.Fatalf("an unknown chat: %v", err)
	}
	projects.Update(p.ID, func(x *project.Project) { x.Status = project.Paused })
	if _, err := r.run(context.Background(), job); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("a paused project's task ran: %v", err)
	}
	if model.calls() != 1 {
		t.Fatalf("the model was called %d times", model.calls())
	}
}

func TestAProjectsCardIsDoneByItsOwnStaff(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "done"}
	projects := &project.Store{Path: filepath.Join(home, "sessions.db")}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Projects: projects})
	t.Cleanup(rt.Close)
	p, _ := projects.Add(project.Project{Name: "Acme", SpendPerDay: 2})
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	agents.Save(persona.Agent{Name: "Mia", Instructions: "MY OWN MIA"})
	staff, err := agents.Save(persona.Agent{Project: p.ID, Role: "Marketer", Name: "Mia", Instructions: "PROJECT MIA"})
	if err != nil {
		t.Fatal(err)
	}
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents}
	job := cron.Job{ID: "jm", Kind: cron.KindTask, Prompt: "Card: write a post", Gateway: "web", ChatID: p.ChatID, Agent: "Mia"}
	if _, err := r.run(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(model.system) != 1 || !strings.Contains(model.system[0], "PROJECT MIA") || strings.Contains(model.system[0], "MY OWN MIA") || !strings.Contains(model.system[0], "the Marketer") {
		t.Fatalf("the card was not done by the project's Mia: %q", model.system)
	}
	agents.SetPaused(staff.ID, true)
	if _, err := r.run(context.Background(), job); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("a paused staff member worked: %v", err)
	}
	// The person's own chat does not reach the project's staff.
	own := cron.Job{ID: "jo", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: 1, Agent: "Mia"}
	if _, err := r.run(context.Background(), own); err != nil {
		t.Fatal(err)
	}
	if len(model.system) != 2 || !strings.Contains(model.system[1], "MY OWN MIA") {
		t.Fatalf("%q", model.system)
	}
}
