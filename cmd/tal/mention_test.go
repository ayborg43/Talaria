package main

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"talaria/internal/app"
	"talaria/internal/cron"
	"talaria/internal/execenv"
	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/project"
	"talaria/internal/provider"
)

// "@Kai …" from another chat reaches Kai in its project's chat, Kai's answer is sent back to that chat once, a name
// two projects share asks which, and a name nobody has is left to the agent.
func TestAMentionReachesStaffAndTheAnswerComesBack(t *testing.T) {
	home := t.TempDir()
	model := &spy{reply: "The menu page is half done."}
	projects := &project.Store{Path: filepath.Join(home, "sessions.db")}
	rt := app.Open(app.Config{Home: home, Provider: model, Model: "m", Env: execenv.Local{}, Projects: projects, Cards: &kanban.Store{Path: filepath.Join(home, "sessions.db")}})
	t.Cleanup(rt.Close)
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	chop, _ := projects.Add(project.Project{Name: "Chop Desk", SpendPerDay: 2})
	acme, _ := projects.Add(project.Project{Name: "Acme", SpendPerDay: 2})
	kai, err := agents.Save(persona.Agent{Project: chop.ID, Role: "Engineer", Name: "Kai", Instructions: "Builds the app."})
	if err != nil {
		t.Fatal(err)
	}
	agents.Save(persona.Agent{Project: chop.ID, Role: "Designer", Name: "Mara", Instructions: "Designs it."})
	kicked := 0
	kick := func() { kicked++ }

	agents.Save(persona.Agent{Name: "Inbox", Instructions: "Sorts my mail."}) // one of the person's own agents
	agents.Save(persona.Agent{Project: chop.ID, Role: "Support", Name: "Inbox", Instructions: "Answers customers."})
	if _, ok := mentionStaff(projects, agents, "telegram", 42, "@Inbox sort today's mail", kick); ok {
		t.Fatal("a name of the person's own agent went to staff")
	}
	if reply, ok := mentionStaff(projects, agents, "telegram", 42, "@Inbox/chopdesk hi", kick); !ok || !strings.Contains(reply, "Sent to Inbox") {
		t.Fatalf("the slash did not reach the staff member who shares an own agent's name: %q", reply)
	}
	if _, ok := mentionStaff(projects, agents, "telegram", 42, "@Nobody hello", kick); ok {
		t.Fatal("a name nobody has was not left to the agent")
	}
	if _, ok := mentionStaff(projects, agents, "telegram", 42, "@Kai", kick); ok {
		t.Fatal("a name with no message was taken as one")
	}
	reply, ok := mentionStaff(projects, agents, "telegram", 42, "@kai, how is the menu page going?", kick)
	if !ok || !strings.Contains(reply, "Sent to Kai (Chop Desk)") || kicked != 2 {
		t.Fatalf("the mention did not reach Kai: %v %q", ok, reply)
	}
	log, _ := projects.Chat(chop.ID, 0)
	if len(log) != 2 || log[1].Text != "how is the menu page going?" || log[1].Who != "You to Kai" {
		t.Fatalf("the message is not in the project's chat: %+v", log)
	}
	waits, _ := projects.ChatWaits(chop.ID)
	if len(waits) != 2 || waits[1].Agent != kai.ID {
		t.Fatalf("Kai does not owe an answer: %+v", waits)
	}

	// Kai answers: in the project's chat, and back in the chat that asked, once.
	var sent []string
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents,
		relay: func(o project.Origin, text string) { sent = append(sent, o.Gateway+":"+text) }}
	job := cron.Job{ID: "jc", Kind: cron.KindTask, Prompt: "(written when it runs)", Gateway: "web", ChatID: chop.ChatID, Agent: "Kai", Session: project.SessionChat}
	if _, err := r.run(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != "telegram:Kai (Chop Desk):\nThe menu page is half done." {
		t.Fatalf("the answer did not come back to the chat that asked: %q", sent)
	}
	if _, err := r.run(context.Background(), job); err != nil || len(sent) != 1 {
		t.Fatalf("a later answer went to the chat again: %v %q", err, sent)
	}

	// Two projects have a Kai: the person is asked which, and the slash says.
	agents.Save(persona.Agent{Project: acme.ID, Role: "Engineer", Name: "Kai", Instructions: "Builds the app."})
	if reply, ok := mentionStaff(projects, agents, "web", 1, "@Kai hello", kick); !ok || !strings.Contains(reply, "@Kai/chopdesk") || !strings.Contains(reply, "@Kai/acme") {
		t.Fatalf("a shared name was not asked about: %q", reply)
	}
	if reply, ok := mentionStaff(projects, agents, "web", 1, "@Kai/Acme what is next?", kick); !ok || !strings.Contains(reply, "(Acme)") {
		t.Fatalf("the slash did not pick the project: %q", reply)
	}
	if reply, ok := mentionStaff(projects, agents, "web", 1, "@Kai/Nowhere hi", kick); !ok || !strings.Contains(reply, "No project") {
		t.Fatalf("a project that does not exist: %q", reply)
	}
	// A paused project still takes the message, and says when it will be answered.
	projects.Update(acme.ID, func(x *project.Project) { x.Status = project.Paused })
	if reply, _ := mentionStaff(projects, agents, "web", 1, "@Kai/acme hi", kick); !strings.Contains(reply, "once it is active again") {
		t.Fatalf("%q", reply)
	}
}

func TestParseMention(t *testing.T) {
	for text, want := range map[string]project.Mention{
		"@Kai how is it going?":     {Name: "Kai", Text: "how is it going?"},
		"  @Kai: status\nplease":    {Name: "Kai", Text: "status\nplease"},
		"@Kai/acme-shoes what next": {Name: "Kai", Project: "acme-shoes", Text: "what next"},
		"@Kai\tnow":                 {Name: "Kai", Text: "now"},
	} {
		if got, ok := project.ParseMention(text); !ok || got != want {
			t.Errorf("%q: got %+v %v", text, got, ok)
		}
	}
	for _, text := range []string{"@Kai", "hello @Kai there", "@ Kai hi", "@kai@x.com hi", "@"} {
		if m, ok := project.ParseMention(text); ok {
			t.Errorf("%q was taken as a mention: %+v", text, m)
		}
	}
}

type downModel struct{}

func (downModel) Chat(context.Context, provider.Request) (provider.Message, error) {
	return provider.Message{}, errors.New("the model is down")
}

// A chat answer that fails is posted once, as the answer, and not tried again: each try would post it again.
func TestAFailedChatAnswerIsNotTriedAgain(t *testing.T) {
	home := t.TempDir()
	projects := &project.Store{Path: filepath.Join(home, "sessions.db")}
	rt := app.Open(app.Config{Home: home, Provider: downModel{}, Model: "m", Env: execenv.Local{}, Projects: projects, Cards: &kanban.Store{Path: filepath.Join(home, "sessions.db")}})
	t.Cleanup(rt.Close)
	agents := &persona.Store{Path: filepath.Join(home, "agents.json")}
	p, _ := projects.Add(project.Project{Name: "Chop", SpendPerDay: 2})
	agents.Save(persona.Agent{Project: p.ID, Role: "Engineer", Name: "Kai", Instructions: "Builds it."})
	r := &jobRunner{rt: rt, allowed: map[int64]bool{1: true}, agents: agents}
	_, err := r.run(context.Background(), cron.Job{ID: "jf", Kind: cron.KindTask, Prompt: "x", Gateway: "web", ChatID: p.ChatID, Agent: "Kai", Session: project.SessionChat})
	if err == nil || reflect.TypeOf(err).String() != "*cron.finalError" {
		t.Fatalf("a failed chat answer may be tried again: %T %v", err, err)
	}
	log, _ := projects.Chat(p.ID, 0)
	if len(log) != 1 || !strings.Contains(log[0].Text, "the model is down") {
		t.Fatalf("the failure was not posted once: %+v", log)
	}
}
