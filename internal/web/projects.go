package web

import (
	"errors"
	"net/http"
	"strings"

	"talaria/internal/kanban"
	"talaria/internal/project"
)

// projectView is a project as the app shows it: the project, and how its day is going.
type projectView struct {
	project.Project
	SpentToday float64 `json:"spent_today"`
	Cards      int     `json:"cards"`
	Running    int     `json:"running_now"`
	Waiting    int     `json:"waiting"` // in Review, for the person to look at
}

func (s *Server) projectsOn() bool { return s.Projects != nil && s.Cards != nil }

func (s *Server) viewOf(p project.Project) projectView {
	v := projectView{Project: p}
	if s.Spend != nil && s.Spend.Ledger != nil {
		v.SpentToday = s.Spend.Ledger.ProjectCost(p.ID, s.Spend.Prices)
	}
	if cards, err := s.Cards.List(project.Gateway, p.ChatID); err == nil {
		v.Cards = len(cards)
		for _, c := range cards {
			switch c.Column {
			case kanban.Running:
				v.Running++
			case kanban.Review:
				v.Waiting++
			}
		}
	}
	return v
}

func (s *Server) projectsState() (map[string]any, error) {
	list, err := s.Projects.List()
	if err != nil {
		return nil, err
	}
	views := []projectView{}
	for _, p := range list {
		views = append(views, s.viewOf(p))
	}
	return map[string]any{"available": true, "projects": views, "max_projects": project.MaxProjects, "max_running": project.MaxRunning,
		"max_brief": project.MaxBriefRunes, "max_spend_per_day": project.MaxSpendPerDay}, nil
}

// projectsGet lists the projects.
func (s *Server) projectsGet(w http.ResponseWriter, r *http.Request) {
	if !s.projectsOn() {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "projects": []projectView{}})
		return
	}
	st, err := s.projectsState()
	if err != nil {
		fail(w, http.StatusInternalServerError, "the projects could not be read")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// projectGet is one project with what its work has reported lately.
func (s *Server) projectGet(w http.ResponseWriter, r *http.Request) {
	if !s.projectsOn() {
		fail(w, http.StatusNotFound, "projects are not set up here")
		return
	}
	p, err := s.Projects.Get(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	feed, err := s.Projects.Feed(p.ID, 30)
	if err != nil {
		fail(w, http.StatusInternalServerError, "its reports could not be read")
		return
	}
	if s.Scrub != nil {
		for i := range feed {
			feed[i].Text = s.Scrub(feed[i].Text)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": s.viewOf(p), "feed": feed, "folder": p.Folder()})
}

// projectsPost makes, changes and removes projects. They are the person's own actions, so none asks again.
func (s *Server) projectsPost(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action      string   `json:"action"`
		ID          string   `json:"id"`
		Name        *string  `json:"name"`
		Brief       *string  `json:"brief"`
		SpendPerDay *float64 `json:"spend_per_day"`
		Running     *int     `json:"running"`
		Status      *string  `json:"status"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !s.projectsOn() {
		fail(w, http.StatusNotImplemented, "projects are not set up here")
		return
	}
	set := func(p *project.Project) {
		if in.Name != nil {
			p.Name = *in.Name
		}
		if in.Brief != nil {
			p.Brief = *in.Brief
		}
		if in.SpendPerDay != nil {
			p.SpendPerDay = *in.SpendPerDay
		}
		if in.Running != nil {
			p.Running = *in.Running
		}
		if in.Status != nil {
			p.Status = strings.ToLower(strings.TrimSpace(*in.Status))
		}
	}
	var p project.Project
	var err error
	switch in.Action {
	case "add":
		set(&p)
		p, err = s.Projects.Add(p)
	case "update":
		p, err = s.Projects.Update(in.ID, set)
		if err == nil && p.Status == project.Active {
			s.boardKick() // cards held while it was paused can start
		}
	case "delete":
		err = s.deleteProject(in.ID)
	default:
		fail(w, http.StatusBadRequest, "that is not something projects do")
		return
	}
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, project.ErrNoProject) {
			code = http.StatusNotFound
		}
		fail(w, code, err.Error())
		return
	}
	st, err := s.projectsState()
	if err != nil {
		fail(w, http.StatusInternalServerError, "the projects could not be read")
		return
	}
	st["project"] = p.ID
	writeJSON(w, http.StatusOK, st)
}

// deleteProject removes an archived project with its board. Its folder is left where it is: files are the person's to
// remove.
func (s *Server) deleteProject(id string) error {
	p, err := s.Projects.Get(id)
	if err != nil {
		return err
	}
	if p.Status != project.Archived {
		return errors.New("archive the project first")
	}
	cards, err := s.Cards.List(project.Gateway, p.ChatID)
	if err != nil {
		return err
	}
	for _, c := range cards {
		if c.Column == kanban.Running {
			return errors.New("one of its cards is still running: stop it first")
		}
	}
	for _, c := range cards {
		if err := s.Cards.Delete(project.Gateway, p.ChatID, c.ID); err != nil {
			return err
		}
	}
	return s.Projects.Delete(p.ID)
}
