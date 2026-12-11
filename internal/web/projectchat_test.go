package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"talaria/internal/persona"
	"talaria/internal/project"
	"talaria/internal/tool"
)

type chatView struct {
	Entries []project.JournalEntry `json:"entries"`
	Staff   []struct {
		ID, Name string
		Paused   bool
	} `json:"staff"`
	Pending []struct{ Name, State string } `json:"pending"`
}

// The person writes in a project's chat to one staff member or everyone; each one asked owes an answer, which shows as
// waiting until it is started, and the answer appears in the chat with the work around it.
func TestAProjectsChat(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	r.srv.Staffing = &project.Staffing{Agents: r.srv.Agents}
	kicked := 0
	r.srv.ProjectsKick = func() { kicked++ }
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "spend_per_day": 3})
	id := v.Project
	p, _ := r.srv.Projects.Get(id)
	mia, _ := r.srv.Agents.Save(persona.Agent{Project: id, Role: "Marketer", Name: "Mia", Instructions: "x"})
	ola, _ := r.srv.Agents.Save(persona.Agent{Project: id, Role: "Writer", Name: "Ola", Instructions: "x"})
	chat := func(body map[string]any) (int, chatView) {
		body["action"], body["id"] = "chat", id
		resp, raw := r.do("POST", "/api/projects", body)
		var c chatView
		json.Unmarshal(raw, &c)
		return resp.StatusCode, c
	}
	code, c := chat(map[string]any{"agent": mia.ID, "text": "How is the landing page going?"})
	if code != 200 || len(c.Entries) != 1 || c.Entries[0].Who != "You to Mia" || kicked != 1 {
		t.Fatalf("to Mia: %d %+v kicked %d", code, c, kicked)
	}
	if len(c.Pending) != 1 || c.Pending[0].Name != "Mia" || c.Pending[0].State != "waiting" {
		t.Fatalf("Mia should owe an answer: %+v", c.Pending)
	}
	if code, _ := chat(map[string]any{"text": "  "}); code != 400 {
		t.Fatal("an empty message should be refused")
	}
	if code, _ := chat(map[string]any{"agent": "nobody", "text": "hi"}); code != 404 {
		t.Fatal("a message to someone not on the staff should be refused")
	}
	r.srv.Agents.SetPaused(ola.ID, true)
	if code, _ := chat(map[string]any{"agent": ola.ID, "text": "hi"}); code != 400 {
		t.Fatal("a paused staff member cannot be written to")
	}
	if _, c = chat(map[string]any{"text": "Team: anything blocked?"}); len(c.Pending) != 1 {
		t.Fatalf("to everyone asks only who is not paused: %+v", c.Pending)
	}
	waits, _ := r.srv.Projects.ChatWaits(id)
	if len(waits) != 1 {
		t.Fatalf("Mia owes one answer, not two: %+v", waits)
	}

	// Mia's session starts: it is answering, its prompt has both messages as the person's own words, and the
	// instructions for its next work session are left alone.
	r.srv.Projects.Instruct(id, []string{mia.ID}, false, "Use the new logo")
	if took, _ := r.srv.Projects.TakeChatWait(id, mia.ID); !took {
		t.Fatal("the owed answer was not taken")
	}
	if took, _ := r.srv.Projects.TakeChatWait(id, mia.ID); took {
		t.Fatal("an owed answer is started once")
	}
	resp, raw := r.do("GET", "/api/projects/"+id+"/chat", nil)
	json.Unmarshal(raw, &c)
	if resp.StatusCode != 200 || len(c.Pending) != 1 || c.Pending[0].State != "answering" {
		t.Fatalf("Mia should be answering: %d %+v", resp.StatusCode, c.Pending)
	}
	w := project.Workday{Store: r.srv.Projects, Cards: r.srv.Cards, Project: p, Agent: mia, Day: project.DayOf(time.Now())}
	prompt, _ := w.ChatPrompt()
	if !strings.Contains(prompt, "How is the landing page going?") || !strings.Contains(prompt, "anything blocked?") || !strings.Contains(prompt, "plan_add") {
		t.Fatalf("chat prompt: %s", prompt)
	}
	if strings.Contains(w.Written(), "Use the new logo") {
		t.Fatal("the written part must not carry instructions")
	}
	if m, _ := r.srv.Projects.Messages(id, 10); len(m) == 0 || m[0].Read {
		t.Fatal("a chat session must leave the person's instructions unread for the next work session")
	}
	reg := tool.NewRegistry()
	project.RegisterWorkday(reg, w, project.SessionChat)
	add, ok := reg.Get("plan_add")
	if !ok {
		t.Fatal("a chat session should be able to add to its next plan")
	}
	if _, err := add.Run(t.Context(), json.RawMessage(`{"text":"Redo the landing page hero"}`)); err != nil {
		t.Fatal(err)
	}
	if ws, _ := r.srv.Projects.Wishes(id, mia.ID); len(ws) != 1 {
		t.Fatalf("the wish should wait for the next plan: %+v", ws)
	}
	if _, ok := reg.Get("plan_set"); ok {
		t.Fatal("a chat session cannot set a plan")
	}
	r.srv.Projects.Log(id, mia.ID, "Mia", project.EntryAnswer, "Half done; I added the hero to tomorrow's plan.")
	last := c.Entries[len(c.Entries)-1].ID
	resp, raw = r.do("GET", "/api/projects/"+id+"/chat?after="+itoa(last), nil)
	c = chatView{}
	json.Unmarshal(raw, &c)
	if len(c.Entries) != 1 || c.Entries[0].Kind != project.EntryAnswer || len(c.Pending) != 0 {
		t.Fatalf("after the answer: %+v", c)
	}
	// Once answered, the next prompt does not ask the same questions again.
	if prompt, _ = w.ChatPrompt(); strings.Contains(prompt, "How is the landing page going?") {
		t.Fatalf("answered messages should be history, not asked again: %s", prompt)
	}
}
