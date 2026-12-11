package web

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/project"
	"talaria/internal/tool"
)

type projectsView struct {
	Available bool `json:"available"`
	Projects  []struct {
		project.Project
		Cards   int `json:"cards"`
		Running int `json:"running_now"`
	} `json:"projects"`
	Project string `json:"project"`
	Error   string `json:"error"`
}

func (r *rig) projects(in any) (int, projectsView) {
	r.t.Helper()
	resp, body := r.do("POST", "/api/projects", in)
	var v projectsView
	if err := json.Unmarshal(body, &v); err != nil {
		r.t.Fatalf("%d %s", resp.StatusCode, body)
	}
	return resp.StatusCode, v
}

func TestProjectsHaveTheirOwnBoards(t *testing.T) {
	r, _, stops := boardRig(t)
	r.srv.Projects = &project.Store{Path: filepath.Join(t.TempDir(), "sessions.db")}
	r.srv.Projects.Path = r.srv.Cards.Path

	if code, v := r.projects(map[string]any{"action": "add", "name": "Acme"}); code != 400 {
		t.Fatalf("a project without a limit: %d %+v", code, v)
	}
	code, v := r.projects(map[string]any{"action": "add", "name": "Acme", "brief": "shoes", "spend_per_day": 4})
	if code != 200 || len(v.Projects) != 1 {
		t.Fatalf("%d %+v", code, v)
	}
	id := v.Projects[0].ID

	// A card on the project's board is not on the conversation's, and the other way round.
	_, b := r.board("POST", map[string]any{"action": "add", "title": "Find suppliers", "project": id})
	r.board("POST", map[string]any{"action": "add", "title": "my own"})
	resp, body := r.do("GET", "/api/board?project="+id, nil)
	var pb boardView
	json.Unmarshal(body, &pb)
	if resp.StatusCode != 200 || len(pb.Cards) != 1 || pb.Cards[0].Title != "Find suppliers" {
		t.Fatalf("project board = %d %+v", resp.StatusCode, pb)
	}
	if _, own := r.board("GET", nil); len(own.Cards) != 1 || own.Cards[0].Title != "my own" {
		t.Fatalf("own board = %+v", own.Cards)
	}
	if resp, _ := r.do("GET", "/api/board?project=nope", nil); resp.StatusCode != 404 {
		t.Fatalf("unknown project: %d", resp.StatusCode)
	}

	// Stopping a running card stops it in the project's chat.
	p, _ := r.srv.Projects.Get(id)
	r.srv.Cards.Move("web", p.ChatID, b.Card, kanban.Ready)
	r.srv.Cards.Edit("web", p.ChatID, b.Card, func(c *kanban.Card) { c.Agent = kanban.Main })
	r.srv.Cards.Claim(b.Card)
	r.srv.Cards.Attach(b.Card, "job1")
	if code, v := r.board("POST", map[string]any{"action": "stop", "id": b.Card, "project": id}); code != 200 || len(*stops) != 1 {
		t.Fatalf("stop: %d %+v %v", code, v, *stops)
	}

	// Pausing, archiving, and deleting only once archived and with nothing running.
	if code, v := r.projects(map[string]any{"action": "update", "id": id, "status": "paused", "spend_per_day": 9}); code != 200 || v.Projects[0].Status != "paused" || v.Projects[0].SpendPerDay != 9 {
		t.Fatalf("%d %+v", code, v)
	}
	if code, _ := r.projects(map[string]any{"action": "delete", "id": id}); code != 400 {
		t.Fatal("a project that is not archived was deleted")
	}
	r.projects(map[string]any{"action": "update", "id": id, "status": "archived"})
	if code, v := r.projects(map[string]any{"action": "delete", "id": id}); code != 400 {
		t.Fatalf("deleted with a card running: %+v", v)
	}
	r.srv.Cards.Finish(b.Card, "job1", "", "done")
	if code, v := r.projects(map[string]any{"action": "delete", "id": id}); code != 200 || len(v.Projects) != 0 {
		t.Fatalf("%d %+v", code, v)
	}
	if left, _ := r.srv.Cards.List("web", p.ChatID); len(left) != 0 {
		t.Fatal("its board was left behind")
	}

	resp, body = r.do("GET", "/api/projects/"+id, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestProjectPageShowsItsFeed(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "spend_per_day": 1})
	r.srv.Projects.Report(v.Project, "Found three suppliers.")
	resp, body := r.do("GET", "/api/projects/"+v.Project, nil)
	var got struct {
		Project project.Project `json:"project"`
		Feed    []project.Entry `json:"feed"`
		Folder  string          `json:"folder"`
	}
	json.Unmarshal(body, &got)
	if resp.StatusCode != 200 || got.Project.Name != "Acme" || len(got.Feed) != 1 || got.Folder == "" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestAProjectsStaffIsProposedThenHiredOnItsPage(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	asked := 0
	r.srv.Staffing = &project.Staffing{Agents: r.srv.Agents,
		Models: func() []project.Model {
			return []project.Model{{Name: "cheap", Session: 0.01, Priced: true}, {Name: "strong", Session: 0.5, Priced: true}}
		},
		Ask: func(context.Context, project.Project, string) (string, error) {
			asked++
			return `[{"role":"Marketer","name":"Mia","instructions":"You find customers.","weight":"routine"},{"role":"Strategist","name":"Bo","instructions":"You plan.","weight":"demanding"}]`, nil
		}}
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "spend_per_day": 3})
	id := v.Project
	type teamView struct {
		Team     []persona.Agent `json:"team"`
		Proposal []project.Hire  `json:"proposal"`
		Cost     float64         `json:"proposal_cost"`
		Error    string          `json:"error"`
	}
	post := func(in map[string]any) (int, teamView) {
		t.Helper()
		in["id"] = id
		resp, body := r.do("POST", "/api/projects", in)
		var tv teamView
		json.Unmarshal(body, &tv)
		return resp.StatusCode, tv
	}
	code, tv := post(map[string]any{"action": "propose_staff"})
	if code != 200 || len(tv.Proposal) != 2 || tv.Proposal[0].Profile != "cheap" || tv.Proposal[1].Profile != "strong" || tv.Cost != 1.53 || len(tv.Team) != 0 {
		t.Fatalf("propose: %d %+v", code, tv)
	}
	// The person unticks one and changes the other's model before hiring.
	mia := tv.Proposal[0]
	mia.Profile = "strong"
	if code, tv := post(map[string]any{"action": "hire", "staff": []project.Hire{mia}}); code != 200 || len(tv.Team) != 1 || tv.Team[0].Profile != "strong" {
		t.Fatalf("hire: %d %+v", code, tv)
	}
	mia.Profile = "missing"
	if code, _ := post(map[string]any{"action": "hire", "staff": []project.Hire{{Role: "X", Name: "Zed", Instructions: "x", Profile: "missing"}}}); code != 400 {
		t.Fatal("hired with a model that does not exist")
	}
	staffID := r.srv.Agents.Team(id)[0].ID

	// Staff are offered on the project's board and not on the conversation's, nor in the person's own agents.
	_, pb := r.board("GET", nil)
	resp, body := r.do("GET", "/api/board?project="+id, nil)
	var projBoard boardView
	json.Unmarshal(body, &projBoard)
	if resp.StatusCode != 200 || len(projBoard.Agents) != 1 || projBoard.Agents[0] != "Mia" || slices.Contains(pb.Agents, "Mia") {
		t.Fatalf("own board %v, project board %v", pb.Agents, projBoard.Agents)
	}
	if r.srv.Convos == nil {
		r.srv.Convos, _ = OpenConvos(filepath.Join(t.TempDir(), "convos.json"))
	}
	if resp, body := r.do("POST", "/api/personas", map[string]any{"action": "remove", "id": staffID}); resp.StatusCode != 404 || len(r.srv.Agents.Team(id)) != 1 {
		t.Fatalf("a project's staff member could be removed from the person's own agents: %d %s", resp.StatusCode, body)
	}
	if code, _ := r.board("POST", map[string]any{"action": "add", "title": "Do it", "agent": "Mia", "project": id}); code != 200 {
		t.Fatal("a card could not be given to the project's staff")
	}
	if code, _ := r.board("POST", map[string]any{"action": "add", "title": "Do it", "agent": "Mia"}); code == 200 {
		t.Fatal("the project's staff were given a card on the person's own board")
	}

	// Edit, pause, let go.
	if code, tv := post(map[string]any{"action": "update_staff", "agent": staffID, "member": project.Hire{Role: "Head of growth", Name: "Mia", Instructions: "You grow it."}}); code != 200 || tv.Team[0].Role != "Head of growth" {
		t.Fatalf("edit: %d %+v", code, tv)
	}
	if code, tv := post(map[string]any{"action": "pause_staff", "agent": staffID, "paused": true}); code != 200 || !tv.Team[0].Paused {
		t.Fatalf("pause: %d %+v", code, tv)
	}
	if code, _ := post(map[string]any{"action": "let_go", "agent": "a-not-here"}); code != 404 {
		t.Fatal("let go someone not on the staff")
	}
	if code, tv := post(map[string]any{"action": "let_go", "agent": staffID}); code != 200 || len(tv.Team) != 0 {
		t.Fatalf("let go: %d %+v", code, tv)
	}
	if asked != 1 {
		t.Fatalf("the model was asked %d times", asked)
	}
}

func TestAProjectsDayIsRunFromItsPage(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	r.srv.Staffing = &project.Staffing{Agents: r.srv.Agents}
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "spend_per_day": 3})
	id := v.Project
	p, _ := r.srv.Projects.Get(id)
	mia, err := r.srv.Agents.Save(persona.Agent{Project: id, Role: "Marketer", Name: "Mia", Instructions: "x"})
	if err != nil {
		t.Fatal(err)
	}
	type dayView struct {
		Day   string `json:"day"`
		Today []struct {
			Agent    string        `json:"agent"`
			Plan     *project.Plan `json:"plan"`
			Proposed []kanban.Card `json:"proposed"`
		} `json:"today"`
		Questions []project.JournalEntry `json:"questions"`
		Journal   []project.JournalEntry `json:"journal"`
		Messages  []project.Message      `json:"messages"`
		Started   int                    `json:"started"`
		Project   project.Project        `json:"project"`
		Error     string                 `json:"error"`
	}
	post := func(in map[string]any) (int, dayView) {
		t.Helper()
		in["id"] = id
		resp, body := r.do("POST", "/api/projects", in)
		var dv dayView
		json.Unmarshal(body, &dv)
		return resp.StatusCode, dv
	}
	// Hours and planning by itself are settings.
	if code, _ := post(map[string]any{"action": "update", "hours": map[string]any{"start": "08:00", "end": "16:00", "weekends": false}, "auto_plan": true}); code != 200 {
		t.Fatalf("hours: %d", code)
	}
	if got, _ := r.srv.Projects.Get(id); got.Hours.Start != "08:00" || got.Hours.Weekends || !got.AutoPlan {
		t.Fatalf("hours: %+v", got)
	}
	r.srv.Projects.Update(id, func(x *project.Project) { x.AutoPlan = false }) // this test approves by hand
	if code, _ := post(map[string]any{"action": "update", "hours": map[string]any{"start": "16:00", "end": "08:00"}}); code != 400 {
		t.Fatal("hours that end before they start")
	}
	// A plan waits; approving it starts its cards.
	w := project.Workday{Store: r.srv.Projects, Cards: r.srv.Cards, Project: p, Agent: mia, Day: project.DayOf(time.Now())}
	reg := tool.NewRegistry()
	project.RegisterWorkday(reg, w, project.SessionPlan)
	plan, _ := reg.Get("plan_set")
	if _, err := plan.Run(context.Background(), json.RawMessage(`{"why":"Launch.","cards":[{"title":"List shops","detail":"20"}]}`)); err != nil {
		t.Fatal(err)
	}
	resp, body := r.do("GET", "/api/projects/"+id, nil)
	var dv dayView
	json.Unmarshal(body, &dv)
	if resp.StatusCode != 200 || len(dv.Today) != 1 || dv.Today[0].Plan == nil || dv.Today[0].Plan.Status != project.PlanWaiting || len(dv.Today[0].Proposed) != 1 {
		t.Fatalf("today: %d %s", resp.StatusCode, body)
	}
	if code, dv := post(map[string]any{"action": "approve_plan", "agent": mia.ID}); code != 200 || dv.Started != 1 || len(dv.Today[0].Proposed) != 0 || dv.Today[0].Plan.Status != project.PlanApproved {
		t.Fatalf("approve: %d %+v", code, dv)
	}
	// Instructions to one or to everyone, and a reply to a question, reach the staff once.
	if code, _ := post(map[string]any{"action": "instruct", "text": "Lagos first."}); code != 200 {
		t.Fatal("instruct the team")
	}
	if code, _ := post(map[string]any{"action": "instruct", "agent": "nobody", "text": "x"}); code != 404 {
		t.Fatal("instructed someone not on the staff")
	}
	qid, _ := r.srv.Projects.Log(id, mia.ID, "Mia", project.EntryQuestion, "May I give discounts?")
	if code, dv := post(map[string]any{"action": "reply", "question": qid, "text": "Up to 10%."}); code != 200 || len(dv.Questions) != 0 {
		t.Fatalf("reply: %d %+v", code, dv)
	}
	got, _ := r.srv.Projects.TakeUnread(id, mia.ID)
	if len(got) != 2 || got[0].Text != "Lagos first." || !strings.Contains(got[1].Text, "Up to 10%.") {
		t.Fatalf("%+v", got)
	}
	// Letting someone go forgets what was waiting for them; the journal keeps their name.
	post(map[string]any{"action": "instruct", "agent": mia.ID, "text": "unread"})
	if code, dv := post(map[string]any{"action": "let_go", "agent": mia.ID}); code != 200 || len(dv.Today) != 0 || len(dv.Journal) == 0 {
		t.Fatalf("let go: %d %+v", code, dv)
	}
	if m, _ := r.srv.Projects.TakeUnread(id, mia.ID); len(m) != 0 {
		t.Fatal("instructions for someone let go stayed")
	}
}

func TestAPlanCanBeChangedAndAStaffMemberHasItsOwnPage(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	r.srv.Staffing = &project.Staffing{Agents: r.srv.Agents}
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "spend_per_day": 3})
	id := v.Project
	p, _ := r.srv.Projects.Get(id)
	mia, _ := r.srv.Agents.Save(persona.Agent{Project: id, Role: "Marketer", Name: "Mia", Instructions: "x"})
	ola, _ := r.srv.Agents.Save(persona.Agent{Project: id, Role: "Writer", Name: "Ola", Instructions: "x"})
	w := project.Workday{Store: r.srv.Projects, Cards: r.srv.Cards, Project: p, Agent: mia, Day: project.DayOf(time.Now())}
	reg := tool.NewRegistry()
	project.RegisterWorkday(reg, w, project.SessionPlan)
	plan, _ := reg.Get("plan_set")
	if _, err := plan.Run(context.Background(), json.RawMessage(`{"why":"x","cards":[{"title":"One","detail":"1"},{"title":"Two","detail":"2"},{"title":"Three","detail":"3"}]}`)); err != nil {
		t.Fatal(err)
	}
	type today struct {
		Agent    string         `json:"agent"`
		Status   string         `json:"status"`
		Proposed []kanban.Card  `json:"proposed"`
		Wishes   []project.Wish `json:"wishes"`
		Next     []string       `json:"next"`
	}
	type page struct {
		Today    []today           `json:"today"`
		Notes    string            `json:"notes"`
		OwnNotes string            `json:"own_notes"`
		Told     []project.Message `json:"told"`
	}
	get := func(q string) page {
		t.Helper()
		_, body := r.do("GET", "/api/projects/"+id+q, nil)
		var pg page
		json.Unmarshal(body, &pg)
		return pg
	}
	post := func(in map[string]any) int {
		t.Helper()
		in["id"] = id
		resp, _ := r.do("POST", "/api/projects", in)
		return resp.StatusCode
	}
	pg := get("")
	cards := pg.Today[0].Proposed
	if pg.Today[0].Status != "waiting" || len(cards) != 3 {
		t.Fatalf("%+v", pg.Today[0])
	}
	// Reorder, change, give to someone else, take out.
	if post(map[string]any{"action": "plan_card_move", "card": cards[2].ID, "dir": "up"}) != 200 {
		t.Fatal("move")
	}
	if got := get("").Today[0].Proposed; got[1].Title != "Three" || got[2].Title != "Two" {
		t.Fatalf("order: %s %s", got[1].Title, got[2].Title)
	}
	if post(map[string]any{"action": "plan_card", "card": cards[0].ID, "title": "One, better", "who": "Ola"}) != 200 {
		t.Fatal("change")
	}
	if post(map[string]any{"action": "plan_card", "card": cards[0].ID, "who": "Nobody"}) != 404 {
		t.Fatal("given to someone not on the staff")
	}
	if post(map[string]any{"action": "plan_card_remove", "card": cards[1].ID}) != 200 {
		t.Fatal("remove")
	}
	pg = get("")
	if len(pg.Today[0].Proposed) != 1 || len(pg.Today[1].Proposed) != 1 || pg.Today[1].Proposed[0].Title != "One, better" {
		t.Fatalf("%+v", pg.Today)
	}
	// Only a card that waits can be changed here.
	r.srv.Cards.Move(project.Gateway, p.ChatID, cards[2].ID, kanban.Ready)
	if post(map[string]any{"action": "plan_card_remove", "card": cards[2].ID}) != 409 {
		t.Fatal("an approved card was changed from the plan")
	}
	// Notes, what to put in the next plan, what it was told.
	if post(map[string]any{"action": "set_notes", "text": "Prices in naira."}) != 200 || post(map[string]any{"action": "set_notes", "agent": ola.ID, "text": "Shop 12 next."}) != 200 {
		t.Fatal("notes")
	}
	if post(map[string]any{"action": "wish", "agent": ola.ID, "text": "Call Ikeja"}) != 200 {
		t.Fatal("wish")
	}
	post(map[string]any{"action": "instruct", "agent": ola.ID, "text": "Lagos first."})
	r.srv.Projects.Log(id, ola.ID, "Ola", project.EntryReport, "Done:\n- a\nNext:\n- Write the post")
	pg = get("?agent=" + ola.ID)
	if pg.Notes != "Prices in naira." || pg.OwnNotes != "Shop 12 next." || len(pg.Told) != 1 || pg.Told[0].Read {
		t.Fatalf("staff page: %+v", pg)
	}
	if o := pg.Today[1]; len(o.Wishes) != 1 || len(o.Next) != 1 || o.Next[0] != "Write the post" {
		t.Fatalf("%+v", o)
	}
	if post(map[string]any{"action": "drop_wish", "agent": ola.ID, "wish": pg.Today[1].Wishes[0].ID}) != 200 || len(get("").Today[1].Wishes) != 0 {
		t.Fatal("drop wish")
	}
}

func TestTemplatesOverviewAndExportImport(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	r.srv.Staffing = &project.Staffing{Agents: r.srv.Agents,
		Models: func() []project.Model {
			return []project.Model{{Name: "cheap", Session: 0.01, Priced: true}, {Name: "strong", Session: 0.5, Priced: true}}
		}}
	resp, body := r.do("GET", "/api/projects", nil)
	var list struct {
		Templates []project.Template `json:"templates"`
	}
	json.Unmarshal(body, &list)
	if resp.StatusCode != 200 || len(list.Templates) != len(project.Templates) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "brief": "Sell shoes.", "spend_per_day": 3})
	id := v.Project
	var prop struct {
		Proposal []project.Hire `json:"proposal"`
		Error    string         `json:"error"`
	}
	_, body = r.do("POST", "/api/projects", map[string]any{"id": id, "action": "propose_staff", "template": "content"})
	json.Unmarshal(body, &prop)
	if len(prop.Proposal) != 3 || prop.Proposal[0].Profile != "strong" || prop.Proposal[1].Profile != "cheap" {
		t.Fatalf("%s", body)
	}
	if resp, _ := r.do("POST", "/api/projects", map[string]any{"id": id, "action": "propose_staff", "template": "nope"}); resp.StatusCode != 404 {
		t.Fatalf("an unknown template gave %d", resp.StatusCode)
	}
	if resp, body := r.do("POST", "/api/projects", map[string]any{"id": id, "action": "hire", "staff": prop.Proposal}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	team := r.srv.Agents.Team(id)
	r.srv.Projects.Ask(project.Action{Project: id, Agent: team[0].ID, Who: team[0].Name, Tool: "shell", Args: `{"command":"rm x"}`})
	r.srv.Projects.Log(id, team[1].ID, team[1].Name, project.EntryQuestion, "Which city first?")

	resp, body = r.do("GET", "/api/projects", nil)
	var ov struct {
		Projects []struct {
			ID        string `json:"id"`
			Staff     int    `json:"staff"`
			NeedsYou  int    `json:"needs_you"`
			Questions int    `json:"questions"`
		} `json:"projects"`
	}
	json.Unmarshal(body, &ov)
	if len(ov.Projects) != 1 || ov.Projects[0].Staff != 3 || ov.Projects[0].NeedsYou != 1 || ov.Projects[0].Questions != 1 {
		t.Fatalf("%s", body)
	}

	resp, body = r.do("GET", "/api/projects/"+id+"/export", nil)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Disposition"), "talaria-project-acme-") {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	var e project.Export
	if err := json.Unmarshal(body, &e); err != nil || e.Format != project.ExportFormat || len(e.Staff) != 3 || len(e.Journal) != 1 {
		t.Fatalf("%v %s", err, body)
	}
	resp, body = r.do("POST", "/api/projects/import", e)
	var imp struct {
		Project string   `json:"project"`
		Notes   []string `json:"notes"`
	}
	json.Unmarshal(body, &imp)
	q, err := r.srv.Projects.Get(imp.Project)
	if resp.StatusCode != 200 || err != nil || q.Status != project.Paused || q.Name != "Acme (2)" || len(r.srv.Agents.Team(q.ID)) != 3 {
		t.Fatalf("%d %s %+v", resp.StatusCode, body, q)
	}
	if resp, _ := r.do("POST", "/api/projects/import", map[string]any{"format": "zip"}); resp.StatusCode != 400 {
		t.Fatalf("a wrong file gave %d", resp.StatusCode)
	}
}

// A post a staff member asks to make can be changed before it is allowed: it is then kept as changed, checked again,
// and the staff member is told.
func TestAPostCanBeEditedBeforeItIsAllowed(t *testing.T) {
	r, _, _ := boardRig(t)
	r.srv.Projects = &project.Store{Path: r.srv.Cards.Path}
	r.srv.Staffing = &project.Staffing{Agents: r.srv.Agents,
		Models: func() []project.Model { return []project.Model{{Name: "cheap", Session: 0.01, Priced: true}} }}
	_, v := r.projects(map[string]any{"action": "add", "name": "Acme", "brief": "Sell shoes.", "spend_per_day": 3})
	id := v.Project
	_, body := r.do("POST", "/api/projects", map[string]any{"id": id, "action": "propose_staff", "template": "saas"})
	var prop struct {
		Proposal []project.Hire `json:"proposal"`
	}
	json.Unmarshal(body, &prop)
	r.do("POST", "/api/projects", map[string]any{"id": id, "action": "hire", "staff": prop.Proposal})
	mia := r.srv.Agents.Team(id)[3]
	ask := func(args string) project.Action {
		a, _, err := r.srv.Projects.Ask(project.Action{Project: id, Agent: mia.ID, Who: mia.Name, Tool: "social_post", Args: args, Shown: "Post on X, in your name:\n\nfirst"})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := ask(`{"site":"x.com","text":"first"}`)
	_, body = r.do("GET", "/api/projects/"+id, nil)
	if !strings.Contains(string(body), `"post":"first"`) || strings.Contains(string(body), `\"site\"`) {
		t.Fatalf("the page gets the post's words, and never the raw call: %s", body)
	}
	if resp, _ := r.do("POST", "/api/projects", map[string]any{"id": id, "action": "allow_action", "action_id": a.ID, "text": strings.Repeat("a", 300)}); resp.StatusCode != 400 {
		t.Fatalf("an edit too long for X gave %d", resp.StatusCode)
	}
	if got, _ := r.srv.Projects.ActionOf(id, a.ID); got.Status != project.ActionPending || got.Args != `{"site":"x.com","text":"first"}` {
		t.Fatalf("a refused edit changes nothing: %+v", got)
	}
	if resp, body := r.do("POST", "/api/projects", map[string]any{"id": id, "action": "allow_action", "action_id": a.ID, "text": "second, better"}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	got, _ := r.srv.Projects.ActionOf(id, a.ID)
	if got.Status != project.ActionAllowed || !strings.Contains(got.Args, `"text":"second, better"`) || !strings.Contains(got.Shown, "second, better") {
		t.Fatalf("%+v", got)
	}
	msgs, _ := r.srv.Projects.Messages(id, 10)
	if len(msgs) == 0 || !strings.Contains(msgs[0].Text, "changed your post") {
		t.Fatalf("the staff member is told: %+v", msgs)
	}
	// Another call's arguments are never changed by a text sent with its allowing.
	other, _, _ := r.srv.Projects.Ask(project.Action{Project: id, Agent: mia.ID, Who: mia.Name, Tool: "shell", Args: `{"command":"ls"}`})
	r.do("POST", "/api/projects", map[string]any{"id": id, "action": "allow_action", "action_id": other.ID, "text": "rm -rf /"})
	if got, _ := r.srv.Projects.ActionOf(id, other.ID); got.Args != `{"command":"ls"}` || got.Status != project.ActionAllowed {
		t.Fatalf("%+v", got)
	}
}
