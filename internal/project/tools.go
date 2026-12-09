package project

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"talaria/internal/persona"
	"talaria/internal/tool"
)

// RegisterTools gives the agent project_list and, when create is set, project_create. Making a project asks first:
// it is a standing place where work runs and money is spent. Changing, pausing or removing one stays with the person.
//
// With staffing, it also gives project_team (read) and, with create, project_staff, which hires a staff for a project
// after the person has seen the whole roster and what it is likely to cost a day.
func RegisterTools(r *tool.Registry, s *Store, create bool, staffing *Staffing) {
	r.Register(tool.Tool{
		Name:        "project_list",
		Description: "List the user's projects: each one's id, name, status, daily spending limit, how many of its tasks run at once, and the start of its brief.",
		Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
		Parallel:    true,
		Run: func(context.Context, json.RawMessage) (string, error) {
			list, err := s.List()
			if err != nil {
				return "", err
			}
			if len(list) == 0 {
				return "there are no projects yet", nil
			}
			lines := make([]string, len(list))
			for i, p := range list {
				lines[i] = Line(p)
			}
			return strings.Join(lines, "\n"), nil
		},
	})
	if staffing != nil && staffing.Agents != nil {
		registerTeam(r, s, staffing, create)
	}
	if !create {
		return
	}
	r.Register(tool.Tool{
		Name: "project_create",
		Description: "Make a project: a piece of work the user keeps apart from the rest (such as one startup), with its own brief, board of cards, folder for files and daily spending limit. " +
			"Use it only when the user asks for a project. The brief should say what the project is, its goals and what is off-limits, in the user's own terms; it is given to every task that works on the project. " +
			"spend_per_day is required: ask the user for it if they have not said. You are asked first. The user changes, pauses or removes projects in the app.",
		Schema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{
			"name":{"type":"string","description":"a short name, at most %d characters"},
			"brief":{"type":"string","description":"what it is, its goals and limits, at most %d characters"},
			"spend_per_day":{"type":"number","description":"the most its work may cost in a day, in dollars"},
			"running":{"type":"integer","minimum":1,"maximum":%d,"description":"how many of its tasks may run at once (default 2)"}},
			"required":["name","spend_per_day"]}`, MaxNameRunes, MaxBriefRunes, MaxRunning)),
		NeedsApproval: true,
		Describe: func(raw json.RawMessage) string {
			var a struct {
				Name        string
				SpendPerDay float64 `json:"spend_per_day"`
			}
			json.Unmarshal(raw, &a)
			return fmt.Sprintf("make the project %q, with a limit of $%.2f a day", a.Name, a.SpendPerDay)
		},
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Name, Brief string
				SpendPerDay float64 `json:"spend_per_day"`
				Running     int
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			p, err := s.Add(Project{Name: a.Name, Brief: a.Brief, SpendPerDay: a.SpendPerDay, Running: a.Running})
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("made the project %s (%s). The user can open it under Projects to see its board, add cards and change its settings.", p.Name, p.ID), nil
		},
	})
}

// find is a project by ID or, failing that, by name.
func find(s *Store, ref string) (Project, error) {
	ref = strings.TrimSpace(ref)
	if p, err := s.Get(ref); err == nil {
		return p, nil
	}
	list, err := s.List()
	if err != nil {
		return Project{}, err
	}
	for _, p := range list {
		if strings.EqualFold(p.Name, ref) {
			return p, nil
		}
	}
	return Project{}, fmt.Errorf("there is no project %q: project_list shows them", ref)
}

type staffArgs struct {
	Project string `json:"project"`
	Staff   []Hire `json:"staff"`
}

func registerTeam(r *tool.Registry, s *Store, st *Staffing, create bool) {
	r.Register(tool.Tool{
		Name:        "project_team",
		Description: "List a project's staff: each one's name, role, model, what it may do, and whether it is paused.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"project":{"type":"string","description":"the project's id or name"}},"required":["project"]}`),
		Parallel:    true,
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			var a struct{ Project string }
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			p, err := find(s, a.Project)
			if err != nil {
				return "", err
			}
			team := st.Agents.Team(p.ID)
			if len(team) == 0 {
				return p.Name + " has no staff yet", nil
			}
			lines := make([]string, len(team))
			for i, m := range team {
				lines[i] = "- " + StaffLine(m)
			}
			return p.Name + "'s staff:\n" + strings.Join(lines, "\n"), nil
		},
	})
	if !create {
		return
	}
	roster := func(raw json.RawMessage) (Project, []persona.Agent, error) {
		var a staffArgs
		if err := json.Unmarshal(raw, &a); err != nil {
			return Project{}, nil, err
		}
		p, err := find(s, a.Project)
		if err != nil {
			return Project{}, nil, err
		}
		staff, err := st.Roster(p, st.Agents.Team(p.ID), a.Staff)
		return p, staff, err
	}
	r.Register(tool.Tool{
		Name: "project_staff",
		Description: fmt.Sprintf("Hire AI staff for one of the user's projects: agents that work on its cards, each with a role. Use it when the user asks to staff a project or employ the people it needs. "+
			"Propose only the roles the brief needs (fewer is better; at most %d staff per project, counting those it has). "+
			"weight picks the model: \"routine\" for routine work gets the cheapest model, \"demanding\" for work that needs judgement gets the strongest. "+
			"The user sees the whole roster and its likely cost a day, and is asked first; they can also make a roster on the project's page, where each person can be edited before hiring.", persona.MaxTeam),
		Schema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{
			"project":{"type":"string","description":"the project's id or name"},
			"staff":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","properties":{
				"role":{"type":"string","description":"a job title, at most %d characters"},
				"name":{"type":"string","description":"a short first name"},
				"instructions":{"type":"string","description":"what this person does on the project and how, in the second person"},
				"weight":{"type":"string","enum":["routine","demanding"]},
				"scopes":{"type":"array","items":{"type":"string","enum":["%s"]},"description":"the tool areas it needs; empty is all"},
				"read_only":{"type":"boolean","description":"true when it only needs to look things up and report"}},
				"required":["role","name","instructions","weight"]}}},
			"required":["project","staff"]}`, persona.MaxTeam, persona.MaxRole, strings.Join(persona.ScopeGroups, `","`))),
		NeedsApproval: true,
		Describe: func(raw json.RawMessage) string {
			p, staff, err := roster(raw)
			if err != nil {
				return "hire staff for a project (the roster is not valid: " + err.Error() + ")"
			}
			var b strings.Builder
			fmt.Fprintf(&b, "hire %d staff for %s", len(staff), p.Name)
			if cost, known := st.Estimate(staff); known {
				fmt.Fprintf(&b, ", about $%.2f a day if each works %d sessions (its limit stays $%.2f a day)", cost, SessionsPerDay, p.SpendPerDay)
			} else {
				fmt.Fprintf(&b, " (a model it uses has no price, so the cost cannot be estimated; its limit stays $%.2f a day)", p.SpendPerDay)
			}
			b.WriteString(":")
			for _, a := range staff {
				fmt.Fprintf(&b, "\n- %s: %s", StaffLine(a), clip(a.Instructions, 220))
			}
			return b.String()
		},
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			p, staff, err := roster(raw)
			if err != nil {
				return "", err
			}
			done, err := st.Hire(staff)
			names := make([]string, len(done))
			for i, a := range done {
				names[i] = a.Name + " (" + a.Role + ")"
			}
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("hired %s for %s. They do the project's cards they are given; the user sees them in the project's Team.", strings.Join(names, ", "), p.Name), nil
		},
	})
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
