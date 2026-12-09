package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"talaria/internal/kanban"
	"talaria/internal/persona"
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
	out := map[string]any{"project": s.viewOf(p), "feed": feed, "folder": p.Folder()}
	for k, v := range s.teamState(p) {
		out[k] = v
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	for k, v := range s.workdayState(p, days, r.URL.Query().Get("agent")) {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

// todayView is one staff member's day: its plan, and the cards that wait for the plan's approval.
type todayView struct {
	Agent    string        `json:"agent"`
	Name     string        `json:"name"`
	Role     string        `json:"role"`
	Hours    string        `json:"hours"`
	Working  bool          `json:"working"` // within its hours now
	Plan     *project.Plan `json:"plan,omitempty"`
	Proposed []kanban.Card `json:"proposed"`
}

// workdayState is a project's day: each staff member's plan, the questions waiting for the person, the journal of the
// last days days (3 unless asked; one agent's alone if agent is set) and the instructions sent lately.
func (s *Server) workdayState(p project.Project, days int, agent string) map[string]any {
	now := time.Now()
	day := project.DayOf(now)
	out := map[string]any{"day": day, "today": []todayView{}, "questions": []project.JournalEntry{}, "journal": []project.JournalEntry{}, "messages": []project.Message{},
		"max_plan_cards": project.MaxPlanCards, "max_message": project.MaxMessageRunes}
	if s.Agents == nil {
		return out
	}
	plans, _ := s.Projects.Plans(p.ID, day)
	cards, _ := s.Cards.List(project.Gateway, p.ChatID)
	var today []todayView
	for _, a := range s.Agents.Team(p.ID) {
		h := p.HoursOf(a)
		v := todayView{Agent: a.ID, Name: a.Name, Role: a.Role, Hours: h.String(), Working: h.Within(now), Proposed: []kanban.Card{}}
		for i := range plans {
			if plans[i].Agent == a.ID {
				v.Plan = &plans[i]
			}
		}
		for _, c := range cards {
			if c.Proposed && strings.EqualFold(c.Agent, a.Name) {
				c.Gateway, c.ChatID = "", 0
				v.Proposed = append(v.Proposed, c)
			}
		}
		today = append(today, v)
	}
	if today != nil {
		out["today"] = today
	}
	scrub := func(es []project.JournalEntry) []project.JournalEntry {
		if s.Scrub != nil {
			for i := range es {
				es[i].Text = s.Scrub(es[i].Text)
			}
		}
		if es == nil {
			es = []project.JournalEntry{}
		}
		return es
	}
	if days <= 0 {
		days = 3
	}
	if q, err := s.Projects.Questions(p.ID); err == nil {
		out["questions"] = scrub(q)
	}
	if j, err := s.Projects.Journal(p.ID, agent, days); err == nil {
		out["journal"] = scrub(j)
	}
	if m, err := s.Projects.Messages(p.ID, 30); err == nil && m != nil {
		out["messages"] = m
	}
	return out
}

// teamState is a project's staff and what is needed to hire more: the models staff can be given, and whether the
// page can ask for a proposal.
func (s *Server) teamState(p project.Project) map[string]any {
	team := []persona.Agent{}
	if s.Agents != nil {
		team = s.Agents.Team(p.ID)
	}
	for i := range team {
		team[i].PrevInstructions = ""
	}
	models := []project.Model{}
	if s.Staffing != nil && s.Staffing.Models != nil {
		models = s.Staffing.Models()
	}
	out := map[string]any{"team": team, "models": models, "max_team": persona.MaxTeam, "max_role": persona.MaxRole,
		"max_instructions": persona.MaxInstructions, "scope_groups": persona.ScopeGroups, "sessions_per_day": project.SessionsPerDay,
		"can_propose": s.Staffing != nil && s.Staffing.Ask != nil && s.Agents != nil}
	if s.Staffing != nil {
		cost, known := s.Staffing.Estimate(team)
		out["team_cost"], out["team_cost_known"] = cost, known
	}
	return out
}

// teamPost proposes, hires, changes, pauses and lets go a project's staff. Hiring is the person's own action on a
// roster they have seen; a proposal hires nobody.
func (s *Server) teamPost(w http.ResponseWriter, r *http.Request, p project.Project, action string, raw []byte) {
	if s.Agents == nil || s.Staffing == nil {
		fail(w, http.StatusNotImplemented, "staff cannot be hired here")
		return
	}
	var in struct {
		Staff    []project.Hire `json:"staff"`
		Agent    string         `json:"agent"`
		Member   *project.Hire  `json:"member"`
		Paused   bool           `json:"paused"`
		Day      string         `json:"day"`
		Why      string         `json:"why"`
		Text     string         `json:"text"`
		Question int64          `json:"question"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		fail(w, http.StatusBadRequest, "that could not be read")
		return
	}
	member := func() (persona.Agent, bool) {
		a, ok := s.Agents.Get(strings.TrimSpace(in.Agent))
		if !ok || a.Project != p.ID {
			fail(w, http.StatusNotFound, "that is not one of this project's staff")
			return a, false
		}
		return a, true
	}
	out := map[string]any{"ok": true}
	switch action {
	case "propose_staff":
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		staff, err := s.Staffing.Propose(ctx, p)
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		hires := make([]project.Hire, len(staff))
		for i, a := range staff {
			hires[i] = project.Hire{Role: a.Role, Name: a.Name, Instructions: a.Instructions, Profile: a.Profile, Scopes: a.Scopes, ReadOnly: a.ReadOnly}
		}
		cost, known := s.Staffing.Estimate(staff)
		out["proposal"], out["proposal_cost"], out["proposal_cost_known"] = hires, cost, known
	case "estimate_staff":
		staff, err := s.Staffing.Roster(p, s.Agents.Team(p.ID), in.Staff)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		cost, known := s.Staffing.Estimate(staff)
		out["proposal_cost"], out["proposal_cost_known"] = cost, known
	case "hire":
		staff, err := s.Staffing.Roster(p, s.Agents.Team(p.ID), in.Staff)
		if err == nil {
			_, err = s.Staffing.Hire(staff)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "update_staff":
		a, ok := member()
		if !ok {
			return
		}
		if in.Member == nil {
			fail(w, http.StatusBadRequest, "say what to change")
			return
		}
		m := in.Member
		if m.Profile != "" && !slices.ContainsFunc(s.Staffing.Models(), func(x project.Model) bool { return x.Name == m.Profile }) {
			fail(w, http.StatusBadRequest, "there is no model profile called "+m.Profile)
			return
		}
		a.Role, a.Name, a.Instructions, a.Profile, a.Scopes, a.ReadOnly, a.Hours = m.Role, m.Name, m.Instructions, m.Profile, m.Scopes, m.ReadOnly, m.Hours
		if _, err := s.Agents.Save(a); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "pause_staff":
		if _, ok := member(); !ok {
			return
		}
		if _, err := s.Agents.SetPaused(in.Agent, in.Paused); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if !in.Paused {
			s.boardKick() // its waiting cards can start
		}
	case "let_go":
		a, ok := member()
		if !ok {
			return
		}
		if cards, err := s.Cards.List(project.Gateway, p.ChatID); err == nil {
			for _, c := range cards {
				if c.Column == kanban.Running && strings.EqualFold(c.Agent, a.Name) {
					fail(w, http.StatusConflict, a.Name+" is working on a card: stop it first")
					return
				}
			}
		}
		if err := s.Agents.Remove(a.ID); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Projects.ForgetStaff(p.ID, a.ID)
		s.Projects.Log(p.ID, a.ID, a.Name, project.EntryInstruction, a.Name+" was let go.")
	case "approve_plan", "decline_plan":
		a, ok := member()
		if !ok {
			return
		}
		day := strings.TrimSpace(in.Day)
		if day == "" {
			day = project.DayOf(time.Now())
		}
		var err error
		if action == "approve_plan" {
			var n int
			n, err = project.Approve(s.Projects, s.Cards, p, a, day)
			out["started"] = n
			s.boardKick()
		} else {
			err = project.Decline(s.Projects, s.Cards, p, a, day, in.Why)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "instruct":
		var to []string
		team := strings.TrimSpace(in.Agent) == ""
		who := "the whole team"
		if team {
			for _, a := range s.Agents.Team(p.ID) {
				to = append(to, a.ID)
			}
		} else {
			a, ok := member()
			if !ok {
				return
			}
			to, who = []string{a.ID}, a.Name
		}
		if err := s.Projects.Instruct(p.ID, to, team, in.Text); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Projects.Log(p.ID, strings.TrimSpace(in.Agent), "you", project.EntryInstruction, "To "+who+": "+in.Text)
	case "reply":
		q, err := s.Projects.Answer(p.ID, in.Question)
		if err != nil {
			fail(w, http.StatusNotFound, err.Error())
			return
		}
		if _, ok := s.Agents.Get(q.Agent); !ok {
			fail(w, http.StatusNotFound, q.Who+" has left the project")
			return
		}
		if err := s.Projects.Instruct(p.ID, []string{q.Agent}, false, "You asked: "+q.Text+"\nThe answer: "+in.Text); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Projects.Log(p.ID, q.Agent, "you", project.EntryReply, "To "+q.Who+": "+in.Text)
	}
	p, _ = s.Projects.Get(p.ID)
	for k, v := range s.teamState(p) {
		out[k] = v
	}
	for k, v := range s.workdayState(p, 0, "") {
		out[k] = v
	}
	out["project"] = s.viewOf(p)
	writeJSON(w, http.StatusOK, out)
}

// projectsPost makes, changes and removes projects, and hires and manages their staff. They are the person's own
// actions, so none asks again.
func (s *Server) projectsPost(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "that is too much")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var in struct {
		Action      string         `json:"action"`
		ID          string         `json:"id"`
		Name        *string        `json:"name"`
		Brief       *string        `json:"brief"`
		SpendPerDay *float64       `json:"spend_per_day"`
		Running     *int           `json:"running"`
		Status      *string        `json:"status"`
		Hours       *persona.Hours `json:"hours"`
		AutoPlan    *bool          `json:"auto_plan"`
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
		if in.Hours != nil {
			p.Hours = *in.Hours
		}
		if in.AutoPlan != nil {
			p.AutoPlan = *in.AutoPlan
		}
	}
	var p project.Project
	switch in.Action {
	case "propose_staff", "estimate_staff", "hire", "update_staff", "pause_staff", "let_go", "approve_plan", "decline_plan", "instruct", "reply":
		p, err := s.Projects.Get(in.ID)
		if err != nil {
			fail(w, http.StatusNotFound, err.Error())
			return
		}
		s.teamPost(w, r, p, in.Action, raw)
		return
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
	if s.Agents != nil {
		if err := s.Agents.RemoveTeam(p.ID); err != nil {
			return err
		}
	}
	return s.Projects.Delete(p.ID)
}
