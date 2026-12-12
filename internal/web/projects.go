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
	"talaria/internal/social"
)

// projectView is a project as the app shows it: the project, and how its day is going.
type projectView struct {
	project.Project
	SpentToday float64 `json:"spent_today"`
	Cards      int     `json:"cards"`
	Running    int     `json:"running_now"`
	Waiting    int     `json:"waiting"` // in Review, for the person to look at
	SpentMonth float64 `json:"spent_month"`
	// What waits for the person, for the overview across projects.
	Proposed  int `json:"proposed"`  // planned cards waiting for approval
	NeedsYou  int `json:"needs_you"` // calls waiting for an OK
	Questions int `json:"questions"` // staff questions not answered
	Staff     int `json:"staff"`     // how many staff it has
}

func (s *Server) projectsOn() bool { return s.Projects != nil && s.Cards != nil }

func (s *Server) viewOf(p project.Project) projectView {
	v := projectView{Project: p}
	if s.Spend != nil && s.Spend.Ledger != nil {
		v.SpentToday = s.Spend.Ledger.ProjectCost(p.ID, s.Spend.Prices)
		v.SpentMonth = s.Spend.Ledger.ProjectMonthCost(p.ID, s.Spend.Prices)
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
			if c.Proposed {
				v.Proposed++
			}
		}
	}
	if acts, err := s.Projects.Actions(p.ID); err == nil {
		for _, a := range acts {
			if a.Status == project.ActionPending {
				v.NeedsYou++
			}
		}
	}
	if qs, err := s.Projects.Questions(p.ID); err == nil {
		v.Questions = len(qs)
	}
	if s.Agents != nil {
		v.Staff = len(s.Agents.Team(p.ID))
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
	return map[string]any{"available": true, "projects": views, "max_projects": project.MaxProjects, "max_running": s.maxRunning(),
		"max_brief": project.MaxBriefRunes, "max_spend_per_day": project.MaxSpendPerDay, "templates": project.Templates}, nil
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
	out := map[string]any{"project": s.viewOf(p), "feed": feed, "folder": p.Folder(), "templates": project.Templates}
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
	// Status is how it is now: working (a card is running), waiting (its plan waits for you), paused, off (outside its
	// hours) or idle.
	Status  string         `json:"status"`
	Running *kanban.Card   `json:"running,omitempty"`
	Next    []string       `json:"next"`   // what its last report said it wants to do next
	Wishes  []project.Wish `json:"wishes"` // what you asked it to put in its next plan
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
	recent, _ := s.Projects.Journal(p.ID, "", 14) // for each one's last report
	var today []todayView
	for _, a := range s.Agents.Team(p.ID) {
		h := p.HoursOf(a)
		v := todayView{Agent: a.ID, Name: a.Name, Role: a.Role, Hours: h.String(), Working: h.Within(now), Proposed: []kanban.Card{}, Next: []string{}, Wishes: []project.Wish{}}
		for i := range plans {
			if plans[i].Agent == a.ID {
				v.Plan = &plans[i]
			}
		}
		for _, c := range cards {
			if !strings.EqualFold(c.Agent, a.Name) {
				continue
			}
			c.Gateway, c.ChatID = "", 0
			if c.Proposed {
				v.Proposed = append(v.Proposed, c)
			}
			if c.Column == kanban.Running && v.Running == nil {
				run := c
				v.Running = &run
			}
		}
		for _, e := range recent { // newest first
			if e.Agent == a.ID && e.Kind == project.EntryReport {
				if n := project.WantsNext(e.Text); n != nil {
					v.Next = n
				}
				break
			}
		}
		if ws, _ := s.Projects.Wishes(p.ID, a.ID); ws != nil {
			v.Wishes = ws
		}
		switch {
		case a.Paused:
			v.Status = "paused"
		case v.Running != nil:
			v.Status = "working"
		case v.Plan != nil && v.Plan.Status == project.PlanWaiting:
			v.Status = "waiting"
		case !v.Working:
			v.Status = "off"
		default:
			v.Status = "idle"
		}
		today = append(today, v)
	}
	notes, _ := s.Projects.Notes(p.ID, "")
	out["notes"] = notes
	acts, _ := s.Projects.Actions(p.ID)
	if acts == nil {
		acts = []project.Action{}
	}
	for i := range acts {
		if s.Scrub != nil {
			acts[i].Shown, acts[i].Result = s.Scrub(acts[i].Shown), s.Scrub(acts[i].Result)
		}
		if acts[i].Tool == "social_post" && acts[i].Status == project.ActionPending { // its words, to change before allowing
			acts[i].Post, acts[i].PostAdd, acts[i].PostImage = social.TextOf(acts[i].Args), social.AddedTo(acts[i].Args), social.PictureOf(acts[i].Args)
			if s.Scrub != nil {
				acts[i].Post = s.Scrub(acts[i].Post)
			}
		}
		acts[i].Args = "" // the page shows what the call does; its raw arguments stay on the server
	}
	out["actions"] = acts
	out["max_notes"] = project.MaxProjectNotes
	out["max_own_notes"] = project.MaxOwnNotes
	if agent != "" { // one staff member's page: its own notes and what you told it
		own, _ := s.Projects.Notes(p.ID, agent)
		out["own_notes"] = own
		told := []project.Message{}
		if ms, err := s.Projects.Messages(p.ID, 200); err == nil {
			for _, m := range ms {
				if m.Agent == agent && len(told) < 30 {
					told = append(told, m)
				}
			}
		}
		out["told"] = told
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
		Card     string         `json:"card"`
		Title    *string        `json:"title"`
		Body     *string        `json:"body"`
		Who      *string        `json:"who"` // the name of the staff member to do a planned card
		Dir      string         `json:"dir"` // up or down
		Wish     int64          `json:"wish"`
		Action   int64          `json:"action_id"`
		Template string         `json:"template"`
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
		var staff []persona.Agent
		var err error
		if in.Template != "" { // a template's staff, given models, with nobody asked
			t, ok := project.TemplateOf(in.Template)
			if !ok {
				fail(w, http.StatusNotFound, "there is no template called "+in.Template)
				return
			}
			team := s.Agents.Team(p.ID)
			hires := t.StaffFor(team)
			if len(hires) == 0 {
				fail(w, http.StatusConflict, "the project has no room for more staff, or has them already")
				return
			}
			staff, err = s.Staffing.Roster(p, team, hires)
		} else {
			staff, err = s.Staffing.Propose(ctx, p)
		}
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
		if p.Lead == a.ID {
			s.Projects.Update(p.ID, func(x *project.Project) { x.Lead = "" })
		}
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
	case "set_notes":
		agent := ""
		if strings.TrimSpace(in.Agent) != "" {
			a, ok := member()
			if !ok {
				return
			}
			agent = a.ID
		}
		if err := s.Projects.SetNotes(p.ID, agent, in.Text); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "plan_card", "plan_card_remove", "plan_card_move":
		c, err := s.Cards.Get(project.Gateway, p.ChatID, in.Card)
		if err != nil {
			fail(w, http.StatusNotFound, "that card is not on this project's board")
			return
		}
		if !c.Proposed {
			fail(w, http.StatusConflict, "only a card that waits for approval can be changed here: it may have been approved already")
			return
		}
		switch action {
		case "plan_card":
			who := c.Agent
			if in.Who != nil {
				a, ok := s.Agents.Member(p.ID, strings.TrimSpace(*in.Who))
				if !ok {
					fail(w, http.StatusNotFound, "that is not one of this project's staff")
					return
				}
				who = a.Name
			}
			_, err = s.Cards.Edit(project.Gateway, p.ChatID, c.ID, func(e *kanban.Card) {
				if in.Title != nil {
					e.Title = *in.Title
				}
				if in.Body != nil {
					e.Body = *in.Body
				}
				e.Agent = who
			})
		case "plan_card_remove":
			err = s.Cards.Delete(project.Gateway, p.ChatID, c.ID)
		default:
			list, _ := s.Cards.List(project.Gateway, p.ChatID)
			var same []kanban.Card
			for _, o := range list {
				if o.Proposed && strings.EqualFold(o.Agent, c.Agent) {
					same = append(same, o)
				}
			}
			i := slices.IndexFunc(same, func(o kanban.Card) bool { return o.ID == c.ID })
			j := i - 1
			if in.Dir == "down" {
				j = i + 1
			}
			if i < 0 || j < 0 || j >= len(same) {
				break
			}
			err = s.Cards.Swap(project.Gateway, p.ChatID, c.ID, same[j].ID)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "wish", "drop_wish":
		a, ok := member()
		if !ok {
			return
		}
		if action == "drop_wish" {
			s.Projects.DropWish(p.ID, a.ID, in.Wish)
			break
		}
		if err := s.Projects.Wish(p.ID, a.ID, in.Text); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Projects.Log(p.ID, a.ID, "you", project.EntryInstruction, "For "+a.Name+"’s next plan: "+in.Text)
	case "allow_action", "refuse_action":
		act, err := s.Projects.ActionOf(p.ID, in.Action)
		if err != nil {
			fail(w, http.StatusNotFound, err.Error())
			return
		}
		to := project.ActionAllowed
		if action == "refuse_action" {
			to = project.ActionRefused
		}
		// A post may be edited before it is allowed: it then goes out as the person wrote it, and the staff member is told.
		edited := ""
		if text := strings.TrimSpace(in.Text); to == project.ActionAllowed && act.Tool == "social_post" && text != "" && text != strings.TrimSpace(social.TextOf(act.Args)) {
			args, shown, err := social.Edited(act.Args, text)
			if err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
			if ok, err := s.Projects.Amend(p.ID, act.ID, args, shown); err != nil || !ok {
				fail(w, http.StatusConflict, "that request no longer waits: it was answered already or let go")
				return
			}
			act.Args, act.Shown, edited = args, shown, text
		}
		if ok, err := s.Projects.Settle(p.ID, act.ID, project.ActionPending, to, ""); err != nil || !ok {
			fail(w, http.StatusConflict, "that request no longer waits: it was answered already or let go")
			return
		}
		if to == project.ActionAllowed {
			if edited != "" {
				s.Projects.Log(p.ID, act.Agent, "you", project.EntryAction, "Allowed, with your changes: "+act.Describe())
				s.Projects.Instruct(p.ID, []string{act.Agent}, false, "The person changed your post before allowing it. It goes out as they wrote it:\n"+edited)
			} else {
				s.Projects.Log(p.ID, act.Agent, "you", project.EntryAction, "Allowed: "+act.Describe())
			}
			if s.ProjectsKick != nil {
				s.ProjectsKick()
			}
			break
		}
		text := "Not allowed: " + act.Describe()
		tell := "The person did not allow your request, so it will not be done: " + act.Describe() + "\nDo not look for another way to do the same thing."
		if why := strings.TrimSpace(in.Why); why != "" {
			text += "\nWhy: " + why
			tell += "\nWhy: " + why
		}
		s.Projects.Log(p.ID, act.Agent, "you", project.EntryAction, text)
		s.Projects.Instruct(p.ID, []string{act.Agent}, false, tell)
	case "chat":
		to := strings.TrimSpace(in.Agent)
		if to != "" {
			if _, ok := member(); !ok {
				return
			}
		}
		if _, err := s.Projects.Post(p, s.Agents.Team(p.ID), to, in.Text); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if s.ProjectsKick != nil {
			s.ProjectsKick() // the staff asked start answering as soon as there is room
		}
		writeJSON(w, http.StatusOK, s.chatState(p, 0))
		return
	case "set_lead":
		lead := ""
		if strings.TrimSpace(in.Agent) != "" {
			a, ok := member()
			if !ok {
				return
			}
			lead = a.ID
		}
		if _, err := s.Projects.Update(p.ID, func(x *project.Project) { x.Lead = lead }); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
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
	case "propose_staff", "estimate_staff", "hire", "update_staff", "pause_staff", "let_go", "approve_plan", "decline_plan", "instruct", "reply",
		"set_notes", "plan_card", "plan_card_remove", "plan_card_move", "wish", "drop_wish", "allow_action", "refuse_action", "set_lead", "chat":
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

// projectExport downloads a project's brief, settings, staff, notes and journal as a file to move or share it.
// What its staff wrote passes through the scrubber, as it does on the page.
func (s *Server) projectExport(w http.ResponseWriter, r *http.Request) {
	if !s.projectsOn() || s.Staffing == nil || s.Agents == nil {
		fail(w, http.StatusNotFound, "projects are not set up here")
		return
	}
	p, err := s.Projects.Get(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	e, err := s.Staffing.Export(s.Projects, p)
	if err != nil {
		fail(w, http.StatusInternalServerError, "the project could not be written out")
		return
	}
	if s.Scrub != nil {
		e.Notes = s.Scrub(e.Notes)
		for i := range e.Staff {
			e.Staff[i].Notes = s.Scrub(e.Staff[i].Notes)
		}
		for i := range e.Journal {
			e.Journal[i].Text = s.Scrub(e.Journal[i].Text)
		}
	}
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(p.Name))
	w.Header().Set("Content-Disposition", `attachment; filename="talaria-project-`+name+`-`+time.Now().Format("20060102")+`.json"`)
	writeJSON(w, http.StatusOK, e)
}

// projectImport makes a project from an exported file. It starts paused: its brief and staff instructions came from
// a file and steer its staff, so the person reads them before resuming it.
func (s *Server) projectImport(w http.ResponseWriter, r *http.Request) {
	if !s.projectsOn() || s.Staffing == nil || s.Agents == nil {
		fail(w, http.StatusNotImplemented, "projects are not set up here")
		return
	}
	var e project.Export
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, project.MaxImportBytes)).Decode(&e); err != nil {
		fail(w, http.StatusBadRequest, "that file could not be read as a project export")
		return
	}
	p, notes, err := s.Staffing.Import(s.Projects, e)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := s.projectsState()
	if err != nil {
		fail(w, http.StatusInternalServerError, "the projects could not be read")
		return
	}
	if notes == nil {
		notes = []string{}
	}
	st["project"], st["notes"] = p.ID, notes
	writeJSON(w, http.StatusOK, st)
}

// chatAnswerWindow is how long a staff member is shown as answering a message before it is taken to have been lost
// (a restart, say).
const chatAnswerWindow = 30 * time.Minute

// chatState is a project's chat: its journal, oldest first, after the entry after, scrubbed as the page's journal is;
// its staff; and who is still to answer, waiting for room or answering now.
func (s *Server) chatState(p project.Project, after int64) map[string]any {
	entries, err := s.Projects.Chat(p.ID, after)
	if err != nil || entries == nil {
		entries = []project.JournalEntry{}
	}
	if s.Scrub != nil {
		for i := range entries {
			entries[i].Text = s.Scrub(entries[i].Text)
		}
	}
	type staffView struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Role   string `json:"role"`
		Paused bool   `json:"paused"`
	}
	type pending struct {
		Name  string `json:"name"`
		State string `json:"state"` // "waiting" for room, or "answering"
	}
	staff, owe := []staffView{}, []pending{}
	var team []persona.Agent
	if s.Agents != nil {
		team = s.Agents.Team(p.ID)
	}
	waits, _ := s.Projects.ChatWaits(p.ID)
	recent, _ := s.Projects.Journal(p.ID, "", 1) // newest first
	for _, a := range team {
		staff = append(staff, staffView{ID: a.ID, Name: a.Name, Role: a.Role, Paused: a.Paused})
		if slices.ContainsFunc(waits, func(w project.ChatWait) bool { return w.Agent == a.ID }) {
			owe = append(owe, pending{Name: a.Name, State: "waiting"})
			continue
		}
		for _, e := range recent { // asked more recently than it answered, and not long ago: it is answering
			if e.Kind == project.EntryAnswer && e.Agent == a.ID {
				break
			}
			if e.Kind == project.EntryChat && (e.Agent == "" || e.Agent == a.ID) {
				if time.Since(e.At) < chatAnswerWindow && !a.Paused {
					owe = append(owe, pending{Name: a.Name, State: "answering"})
				}
				break
			}
		}
	}
	return map[string]any{"entries": entries, "staff": staff, "pending": owe, "status": p.Status}
}

// projectChat is a project's chat, from the entry after on (?after=ID), for the page to poll.
func (s *Server) projectChat(w http.ResponseWriter, r *http.Request) {
	if !s.projectsOn() {
		fail(w, http.StatusNotFound, "projects are not set up here")
		return
	}
	p, err := s.Projects.Get(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	writeJSON(w, http.StatusOK, s.chatState(p, after))
}

// maxRunning is the most tasks a project may be set to run at once: no more than background work runs at once.
func (s *Server) maxRunning() int {
	if s.Cfg == nil {
		return project.MaxRunning
	}
	return min(project.MaxRunning, s.Cfg.Parallel())
}
