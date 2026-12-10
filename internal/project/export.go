package project

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"talaria/internal/persona"
)

const (
	ExportFormat  = "talaria-project"
	ExportVersion = 1
	// MaxExportJournal is how many journal lines an export keeps, the newest.
	MaxExportJournal = 1000
	// MaxImportBytes is the largest export file that can be read back.
	MaxImportBytes = 8 << 20
)

// ExportStaff is one staff member in an export: what it would take to hire it again, and its own notes.
type ExportStaff struct {
	Hire
	Paused bool   `json:"paused,omitempty"`
	Notes  string `json:"notes,omitempty"`
}

// ExportEntry is one journal line in an export. Staff is the name of the staff member it is about, "" for the person
// or the whole team.
type ExportEntry struct {
	Staff string    `json:"staff,omitempty"`
	Who   string    `json:"who"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	Done  bool      `json:"done,omitempty"`
}

// Export is a project written out to be moved or shared: its brief and settings, staff, notes and journal. It leaves
// out the board, its files, its spending and what waited for the person's OK.
type Export struct {
	Format      string        `json:"format"`
	Version     int           `json:"version"`
	Exported    time.Time     `json:"exported"`
	Name        string        `json:"name"`
	Brief       string        `json:"brief,omitempty"`
	SpendPerDay float64       `json:"spend_per_day"`
	Running     int           `json:"running"`
	Hours       persona.Hours `json:"hours"`
	AutoPlan    bool          `json:"auto_plan,omitempty"`
	Lead        string        `json:"lead,omitempty"` // the lead's name
	Notes       string        `json:"notes,omitempty"`
	Staff       []ExportStaff `json:"staff"`
	Journal     []ExportEntry `json:"journal"`
}

// Export writes a project out.
func (st *Staffing) Export(s *Store, p Project) (Export, error) {
	e := Export{Format: ExportFormat, Version: ExportVersion, Exported: s.now().UTC(), Name: p.Name, Brief: p.Brief,
		SpendPerDay: p.SpendPerDay, Running: p.Running, Hours: p.Hours, AutoPlan: p.AutoPlan, Staff: []ExportStaff{}, Journal: []ExportEntry{}}
	var err error
	if e.Notes, err = s.Notes(p.ID, ""); err != nil {
		return e, err
	}
	names := map[string]string{}
	models := st.models()
	demanding, routine := Pick(models, Demanding), Pick(models, Routine)
	for _, a := range st.Agents.Team(p.ID) {
		names[a.ID] = a.Name
		if a.ID == p.Lead {
			e.Lead = a.Name
		}
		weight := ""
		if a.Profile != "" && demanding != routine {
			weight = Routine
			if a.Profile == demanding {
				weight = Demanding
			}
		}
		own, err := s.Notes(p.ID, a.ID)
		if err != nil {
			return e, err
		}
		e.Staff = append(e.Staff, ExportStaff{Hire: Hire{Role: a.Role, Name: a.Name, Instructions: a.Instructions, Weight: weight,
			Profile: a.Profile, Scopes: slices.Clone(a.Scopes), ReadOnly: a.ReadOnly, Hours: a.Hours}, Paused: a.Paused, Notes: own})
	}
	err = s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT agent, who, at, kind, text, done FROM project_journal WHERE project = ? ORDER BY at DESC, id DESC LIMIT ?`,
			p.ID, MaxExportJournal)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x ExportEntry
			var agent string
			var at int64
			var done int
			if err := rows.Scan(&agent, &x.Who, &at, &x.Kind, &x.Text, &done); err != nil {
				return err
			}
			x.Staff, x.At, x.Done = names[agent], time.Unix(0, at).UTC(), done == 1
			if agent != "" && x.Staff == "" {
				x.Staff = x.Who // someone who has been let go: kept under the name it had
			}
			e.Journal = append(e.Journal, x)
		}
		return rows.Err()
	})
	slices.Reverse(e.Journal) // oldest first, as it happened
	return e, err
}

var journalKinds = []string{EntryPlan, EntryApproved, EntryDeclined, EntryResult, EntryReport, EntryInstruction, EntryQuestion, EntryReply,
	EntryHandoff, EntryAction}

// Import makes a project from an export, paused so that nothing runs before the person has read its brief and staff
// instructions, which steer its staff. A model profile this machine does not have is chosen again by the work's
// weight. It says what it changed on the way.
func (st *Staffing) Import(s *Store, e Export) (Project, []string, error) {
	var notes []string
	switch {
	case e.Format != ExportFormat:
		return Project{}, nil, errors.New("that is not a Talaria project export")
	case e.Version < 1 || e.Version > ExportVersion:
		return Project{}, nil, fmt.Errorf("that export is version %d, which this Talaria cannot read: update it", e.Version)
	case len(e.Staff) > persona.MaxTeam:
		return Project{}, nil, fmt.Errorf("a project has at most %d staff, and that one has %d", persona.MaxTeam, len(e.Staff))
	}
	name := squash(e.Name)
	if list, err := s.List(); err == nil {
		taken := func(n string) bool {
			return slices.ContainsFunc(list, func(o Project) bool { return strings.EqualFold(o.Name, n) })
		}
		for i := 2; taken(name) && i < 100; i++ {
			name = fmt.Sprintf("%s (%d)", squash(e.Name), i)
		}
		if name != squash(e.Name) {
			notes = append(notes, fmt.Sprintf("There is already a project called %s, so this one is called %s.", e.Name, name))
		}
	}
	known := map[string]bool{}
	for _, m := range st.models() {
		known[m.Name] = true
	}
	hires := make([]Hire, len(e.Staff))
	for i, x := range e.Staff {
		hires[i] = x.Hire
		if hires[i].Profile != "" && !known[hires[i].Profile] {
			notes = append(notes, fmt.Sprintf("%s used the model %s, which is not set up here, so a model was chosen again.", x.Name, x.Profile))
			hires[i].Profile = ""
		}
	}
	if len(hires) > 0 { // checked before anything is made
		if _, err := st.Roster(Project{Name: name}, nil, hires); err != nil {
			return Project{}, nil, err
		}
	}
	p, err := s.Add(Project{Name: name, Brief: e.Brief, SpendPerDay: e.SpendPerDay, Running: e.Running, Hours: e.Hours, AutoPlan: e.AutoPlan})
	if err != nil {
		return p, nil, err
	}
	undo := func(err error) (Project, []string, error) {
		st.Agents.RemoveTeam(p.ID)
		s.Update(p.ID, func(q *Project) { q.Status = Archived })
		s.Delete(p.ID)
		return Project{}, nil, err
	}
	ids := map[string]string{} // name → new ID
	if len(hires) > 0 {
		staff, err := st.Roster(p, nil, hires)
		if err != nil {
			return undo(err)
		}
		hired, err := st.Hire(staff)
		if err != nil {
			return undo(err)
		}
		for i, a := range hired {
			ids[strings.ToLower(a.Name)] = a.ID
			if e.Staff[i].Paused {
				st.Agents.SetPaused(a.ID, true)
			}
			if n := e.Staff[i].Notes; n != "" {
				if err := s.SetNotes(p.ID, a.ID, n); err != nil {
					notes = append(notes, fmt.Sprintf("%s's notes were not kept: %v.", a.Name, err))
				}
			}
		}
	}
	if e.Notes != "" {
		if err := s.SetNotes(p.ID, "", e.Notes); err != nil {
			notes = append(notes, fmt.Sprintf("The project's notes were not kept: %v.", err))
		}
	}
	p, err = s.Update(p.ID, func(q *Project) {
		q.Status = Paused
		q.Lead = ids[strings.ToLower(strings.TrimSpace(e.Lead))]
	})
	if err != nil {
		return undo(err)
	}
	old := s.now().AddDate(0, 0, -JournalDays)
	err = s.with(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		n := 0
		for _, x := range e.Journal {
			text := cut(clean(x.Text), MaxJournalRunes)
			if text == "" || x.At.Before(old) || !slices.Contains(journalKinds, x.Kind) || n >= MaxExportJournal {
				continue
			}
			agent := ""
			if x.Staff != "" {
				if agent = ids[strings.ToLower(x.Staff)]; agent == "" {
					agent = "-" // someone no longer on the staff
				}
			}
			done := 0
			if x.Done {
				done = 1
			}
			if _, err := tx.Exec(`INSERT INTO project_journal(project, agent, who, day, at, kind, text, done) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
				p.ID, agent, cut(squash(x.Who), MaxNameRunes), DayOf(x.At.In(time.Local)), x.At.UnixNano(), x.Kind, text, done); err != nil {
				return err
			}
			n++
		}
		return tx.Commit()
	})
	if err != nil {
		notes = append(notes, fmt.Sprintf("Its journal was not kept: %v.", err))
	}
	return p, notes, nil
}
