package web

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"talaria/internal/kanban"
	"talaria/internal/project"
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
