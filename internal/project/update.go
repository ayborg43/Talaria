package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"talaria/internal/tool"
)

// projectChange is what project_update may change. A field left out stays as it is.
type projectChange struct {
	Project     string
	Name        *string
	Brief       *string
	SpendPerDay *float64 `json:"spend_per_day"`
	Running     *int
	Status      *string
}

func (c projectChange) apply(p *Project) {
	if c.Name != nil {
		p.Name = strings.TrimSpace(*c.Name)
	}
	if c.Brief != nil {
		p.Brief = strings.TrimSpace(*c.Brief)
	}
	if c.SpendPerDay != nil {
		p.SpendPerDay = *c.SpendPerDay
	}
	if c.Running != nil {
		p.Running = *c.Running
	}
	if c.Status != nil {
		p.Status = strings.ToLower(strings.TrimSpace(*c.Status))
	}
}

// registerUpdate gives the person's own chat project_update: change a project's name, brief, daily limit, how many of
// its tasks run at once, or pause it and set it going again. It is put to the person with each change written out.
// Archiving and deleting stay on the project's page.
func registerUpdate(r *tool.Registry, s *Store, st *Staffing) {
	parallel := func() int {
		if st == nil || st.Parallel == nil {
			return 0
		}
		return st.Parallel()
	}
	// plan reads the change and the project as it would be after it, without changing anything.
	plan := func(raw json.RawMessage) (before, after Project, c projectChange, err error) {
		if err = json.Unmarshal(raw, &c); err != nil {
			return
		}
		if c.Name == nil && c.Brief == nil && c.SpendPerDay == nil && c.Running == nil && c.Status == nil {
			err = errors.New("say what to change: name, brief, spend_per_day, running or status")
			return
		}
		if c.Status != nil {
			if st := strings.ToLower(strings.TrimSpace(*c.Status)); st != Active && st != Paused {
				err = errors.New("status here is active or paused; archiving a project is done on its page")
				return
			}
		}
		if before, err = Find(s, c.Project); err != nil {
			return
		}
		after = before
		c.apply(&after)
		after, err = Check(after)
		return
	}
	r.Register(tool.Tool{
		Name: "project_update",
		Description: "Change one of the user's projects when they ask: its name, brief, daily spending limit (spend_per_day, dollars), how many of its tasks may run at once (running), " +
			"or its status (paused to stop its work, active to set it going again). Give only what changes. The user is shown each change and confirms. " +
			"Archiving or deleting a project, and its staff, are done elsewhere.",
		Schema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{
			"project":{"type":"string","description":"the project's id or name"},
			"name":{"type":"string","description":"a new name, at most %d characters"},
			"brief":{"type":"string","description":"the whole new brief, at most %d characters"},
			"spend_per_day":{"type":"number","description":"the most its work may cost in a day, in dollars"},
			"running":{"type":"integer","minimum":1,"maximum":%d,"description":"how many of its tasks may run at once"},
			"status":{"type":"string","enum":["active","paused"]}},
			"required":["project"]}`, MaxNameRunes, MaxBriefRunes, MaxRunning)),
		NeedsApproval: true,
		Check: func(raw json.RawMessage) error {
			_, _, _, err := plan(raw)
			return err
		},
		Describe: func(raw json.RawMessage) string {
			before, after, _, err := plan(raw)
			if err != nil {
				return "change a project: " + err.Error()
			}
			lines := append([]string{"Change " + before.Name + ":"}, changes(before, after, parallel())...)
			return strings.Join(lines, "\n")
		},
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			before, _, c, err := plan(raw)
			if err != nil {
				return "", err
			}
			after, err := s.Update(before.ID, c.apply)
			if err != nil {
				return "", err
			}
			if after.Status == Active && st != nil && st.Kick != nil {
				st.Kick() // cards that waited for room or for it to be set going start
			}
			done := changes(before, after, parallel())
			if len(done) == 0 {
				return after.Name + " was already set that way", nil
			}
			return "Changed " + after.Name + ":\n" + strings.Join(done, "\n"), nil
		},
	})
}

// changes are the differences between a project before and after, a line each.
func changes(before, after Project, parallel int) []string {
	var out []string
	if after.Name != before.Name {
		out = append(out, fmt.Sprintf("- name: %s → %s", before.Name, after.Name))
	}
	if after.Brief != before.Brief {
		out = append(out, "- brief: replaced ("+fmt.Sprint(len([]rune(after.Brief)))+" characters)")
	}
	if after.SpendPerDay != before.SpendPerDay {
		out = append(out, fmt.Sprintf("- daily limit: $%.2f → $%.2f", before.SpendPerDay, after.SpendPerDay))
	}
	if after.Running != before.Running {
		line := fmt.Sprintf("- tasks at once: %d → %d", before.Running, after.Running)
		if parallel > 0 && after.Running > parallel {
			line += fmt.Sprintf(" (the server runs at most %d background jobs at once, across everything, so no more than %d of its tasks run together until that is raised in Settings → AI models)", parallel, parallel)
		}
		out = append(out, line)
	}
	if after.Status != before.Status {
		out = append(out, fmt.Sprintf("- status: %s → %s", before.Status, after.Status))
	}
	return out
}
