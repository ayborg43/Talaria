package project

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"talaria/internal/tool"
)

// RegisterTools gives the agent project_list and, when create is set, project_create. Making a project asks first:
// it is a standing place where work runs and money is spent. Changing, pausing or removing one stays with the person.
func RegisterTools(r *tool.Registry, s *Store, create bool) {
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
