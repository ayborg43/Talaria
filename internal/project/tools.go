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
	registerRequests(r, s, create, staffing)
	if create {
		registerUpdate(r, s, staffing)
	}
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
			"spend_per_day is required: ask the user for it if they have not said. You are asked first. Change one later with project_update; archiving or removing one is done in the app. " +
			"When the project is one of these kinds, give template and write the brief by filling in the template's brief: " + templateList() + " " +
			"Leave the template out and its brief is refused; fill every [square bracket] from what the user said, and ask them for what they have not said rather than guessing.",
		Schema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{
			"name":{"type":"string","description":"a short name, at most %d characters"},
			"brief":{"type":"string","description":"what it is, its goals and limits, at most %d characters"},
			"spend_per_day":{"type":"number","description":"the most its work may cost in a day, in dollars"},
			"running":{"type":"integer","minimum":1,"maximum":%d,"description":"how many of its tasks may run at once (default 2); the user's limit on background work at once still holds"},
			"template":{"type":"string","enum":["%s"],"description":"the kind of project, when it is one of the templates"}},
			"required":["name","spend_per_day"]}`, MaxNameRunes, MaxBriefRunes, MaxRunning, strings.Join(TemplateIDs(), `","`))),
		// Asked first, unless the call is refused anyway (a template's brief missing or not filled in): then the
		// model is told what to do without the person being asked about a project that would not be made.
		// A project keeps spending every day once staffed, so it asks even where only deleting and posting do.
		NeedsApprovalFor: func(raw json.RawMessage) bool { return createWouldRun(raw) },
		RiskFor: func(raw json.RawMessage) tool.Risk {
			if createWouldRun(raw) {
				return tool.RiskSpends
			}
			return 0
		},
		Egress: tool.Always,
		Describe: func(raw json.RawMessage) string {
			var a struct {
				Name, Brief, Template string
				SpendPerDay           float64 `json:"spend_per_day"`
			}
			json.Unmarshal(raw, &a)
			kind := ""
			if t, ok := TemplateOf(a.Template); ok {
				kind = " (" + t.Name + ")"
			}
			d := fmt.Sprintf("make the project %q%s, with a limit of $%.2f a day", a.Name, kind, a.SpendPerDay)
			if b := strings.TrimSpace(a.Brief); b != "" {
				d += ", and this brief, which every task on it is given:\n" + clip(b, 600)
			}
			return d
		},
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Name, Brief, Template string
				SpendPerDay           float64 `json:"spend_per_day"`
				Running               int
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			t, ok := TemplateOf(a.Template)
			if a.Template != "" && !ok {
				return "", fmt.Errorf("there is no template called %q: use one of %s, or none", a.Template, strings.Join(TemplateIDs(), ", "))
			}
			if err := checkTemplateBrief(t, ok, a.Brief); err != nil {
				return "", err
			}
			p, err := s.Add(Project{Name: a.Name, Brief: a.Brief, SpendPerDay: a.SpendPerDay, Running: a.Running})
			if err != nil {
				return "", err
			}
			out := fmt.Sprintf("made the project %s (%s). The user can open it under Projects to see its board, add cards and change its settings.", p.Name, p.ID)
			if ok && staffing != nil && staffing.Agents != nil {
				names := make([]string, len(t.Staff))
				for i, h := range t.Staff {
					names[i] = h.Name + " (" + h.Role + ")"
				}
				out += fmt.Sprintf(" The %s template's staff are %s: offer to hire them, with project_staff and template %q; nobody is hired until the user agrees.", t.Name, strings.Join(names, ", "), t.ID)
			}
			return out, nil
		},
	})
}

// createWouldRun is whether a project_create call passes its template check, so that asking about it means something.
func createWouldRun(raw json.RawMessage) bool {
	var a struct{ Brief, Template string }
	json.Unmarshal(raw, &a)
	t, ok := TemplateOf(a.Template)
	return (a.Template == "" || ok) && checkTemplateBrief(t, ok, a.Brief) == nil
}

// templateList describes the templates for a tool's description.
func templateList() string {
	parts := make([]string, len(Templates))
	for i, t := range Templates {
		parts[i] = fmt.Sprintf("%s (%s: %s Brief: %q)", t.ID, t.Name, t.About, t.Brief)
	}
	return strings.Join(parts, "; ") + "."
}

// checkTemplateBrief refuses a brief for a project of a template's kind that is missing or still has its blanks.
func checkTemplateBrief(t Template, ok bool, brief string) error {
	if !ok {
		return nil
	}
	if strings.TrimSpace(brief) == "" {
		return fmt.Errorf("write the brief by filling in the %s template's brief, from what the user said; ask them for what they have not said: %s", t.Name, t.Brief)
	}
	if b := t.Blanks(brief); len(b) > 0 {
		return fmt.Errorf("the brief still has %s to fill in: ask the user for it rather than guessing", strings.Join(b, ", "))
	}
	return nil
}

// Find is a project by ID or, failing that, by name.
func Find(s *Store, ref string) (Project, error) {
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
	Project  string `json:"project"`
	Staff    []Hire `json:"staff"`
	Template string `json:"template"`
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
			p, err := Find(s, a.Project)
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
		p, err := Find(s, a.Project)
		if err != nil {
			return Project{}, nil, err
		}
		team := st.Agents.Team(p.ID)
		hires := a.Staff
		if len(hires) == 0 && a.Template != "" {
			t, ok := TemplateOf(a.Template)
			if !ok {
				return p, nil, fmt.Errorf("there is no template called %q: use one of %s", a.Template, strings.Join(TemplateIDs(), ", "))
			}
			if hires = t.StaffFor(team); len(hires) == 0 {
				return p, nil, fmt.Errorf("%s has no room for more staff, or has the %s template's staff already", p.Name, t.Name)
			}
		}
		staff, err := st.Roster(p, team, hires)
		return p, staff, err
	}
	r.Register(tool.Tool{
		Name: "project_staff",
		Description: fmt.Sprintf("Hire AI staff for one of the user's projects: agents that work on its cards, each with a role. Use it when the user asks to staff a project or employ the people it needs. "+
			"Propose only the roles the brief needs (fewer is better; at most %d staff per project, counting those it has). "+
			"weight picks the model: \"routine\" for routine work gets the cheapest model, \"demanding\" for work that needs judgement gets the strongest. "+
			"The user sees the whole roster and its likely cost a day, and is asked first; they can also make a roster on the project's page, where each person can be edited before hiring. "+
			"Instead of staff, give template to hire a template's staff as they are (%s).", persona.MaxTeam, strings.Join(TemplateIDs(), ", ")),
		Schema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{
			"project":{"type":"string","description":"the project's id or name"},
			"staff":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","properties":{
				"role":{"type":"string","description":"a job title, at most %d characters"},
				"name":{"type":"string","description":"a short first name"},
				"instructions":{"type":"string","description":"what this person does on the project and how, in the second person"},
				"weight":{"type":"string","enum":["routine","demanding"]},
				"scopes":{"type":"array","items":{"type":"string","enum":["%s"]},"description":"the tool areas it needs; empty is all"},
				"read_only":{"type":"boolean","description":"true when it only needs to look things up and report"}},
				"required":["role","name","instructions","weight"]}},
			"template":{"type":"string","enum":["%s"],"description":"hire this template's staff instead of giving staff"}},
			"required":["project"]}`, persona.MaxTeam, persona.MaxRole, strings.Join(persona.ScopeGroups, `","`), strings.Join(TemplateIDs(), `","`))),
		NeedsApproval: true,
		Risk:          tool.RiskSpends, // hired staff work and spend every day, so it asks even where only deleting and posting do
		Egress:        tool.Always,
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
