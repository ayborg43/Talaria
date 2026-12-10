package project

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A project's staff work a day: at the start of their hours each one plans (cards for today and why), the plan waits
// for the person's approval unless the project plans by itself, the cards run on the project's board, and at the end of
// the day each one reports (done, blocked, next, questions). What happened is kept in a journal, day by day. The person
// can send instructions, to one of them or to the whole team, which each reads at the start of its next session; staff
// keep working notes, their own and the project's, which is how they remember from one session to the next.

// Plan statuses.
const (
	PlanDrafting = "drafting" // its plan session has started and not yet set a plan
	PlanWaiting  = "waiting"  // set, waiting for the person's approval
	PlanApproved = "approved" // its cards are in Ready
	PlanDeclined = "declined" // the person said no; its cards were removed
	PlanIdle     = "idle"     // it planned nothing for today
)

// Journal kinds.
const (
	EntryPlan        = "plan"
	EntryApproved    = "approved"
	EntryDeclined    = "declined"
	EntryResult      = "result"
	EntryReport      = "report"
	EntryInstruction = "instruction"
	EntryQuestion    = "question"
	EntryReply       = "reply"
	EntryHandoff     = "handoff" // a staff member handed a follow-up card to another
	EntryAction      = "action"  // something that needed the person's approval: asked for, allowed, refused or done"
)

// Limits.
const (
	JournalDays     = 90 // how long the journal is kept
	MaxJournalRunes = 4000
	MaxMessageRunes = 2000
	MaxProjectNotes = 16 << 10 // bytes of the project's shared notes; the oldest lines go first
	MaxOwnNotes     = 4 << 10  // bytes of one staff member's own notes
	MaxNoteRunes    = 600      // one note added at a time
)

// DayOf is the day t falls on, as the journal and plans name it.
func DayOf(t time.Time) string { return t.Format("2006-01-02") }

// Plan is one staff member's plan for one day.
type Plan struct {
	Project  string    `json:"project"`
	Agent    string    `json:"agent"` // the staff member's ID
	Day      string    `json:"day"`
	Status   string    `json:"status"`
	Why      string    `json:"why,omitempty"`
	Reported bool      `json:"reported"`
	At       time.Time `json:"at"`
}

// JournalEntry is one line of the journal.
type JournalEntry struct {
	ID    int64     `json:"id"`
	Agent string    `json:"agent"` // the staff member's ID, "" for the person or the whole team
	Who   string    `json:"who"`   // its name when it was written, kept after it leaves
	Day   string    `json:"day"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	Done  bool      `json:"done,omitempty"` // a question that has been answered
}

// Message is an instruction from the person to one staff member.
type Message struct {
	ID    int64     `json:"id"`
	Agent string    `json:"agent"`
	At    time.Time `json:"at"`
	Text  string    `json:"text"`
	Team  bool      `json:"team,omitempty"` // it was sent to the whole team
	Read  bool      `json:"read"`
}

func cut(s string, n int) string { // shortens, keeping line breaks
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// with runs f on the database under the store's lock.
func (s *Store) with(f func(db *sql.DB) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return err
	}
	defer db.Close()
	return f(db)
}

// StartPlan marks that a staff member's plan for a day has begun, and says whether it had not already: a day is
// planned once.
func (s *Store) StartPlan(project, agent, day string) (bool, error) {
	var started bool
	err := s.with(func(db *sql.DB) error {
		res, err := db.Exec(`INSERT OR IGNORE INTO project_plans(project, agent, day, status, at) VALUES(?, ?, ?, ?, ?)`, project, agent, day, PlanDrafting, s.now().UnixNano())
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		started = n == 1
		return nil
	})
	return started, err
}

// SetPlan records where a plan stands.
func (s *Store) SetPlan(project, agent, day, status, why string) error {
	return s.with(func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO project_plans(project, agent, day, status, why, at) VALUES(?, ?, ?, ?, ?, ?)
			ON CONFLICT(project, agent, day) DO UPDATE SET status = excluded.status, why = CASE WHEN excluded.why = '' THEN why ELSE excluded.why END, at = excluded.at`,
			project, agent, day, status, cut(clean(why), 1000), s.now().UnixNano())
		return err
	})
}

// MarkReported marks that a staff member's report for a day has begun, and says whether it had not already.
func (s *Store) MarkReported(project, agent, day string) (bool, error) {
	var marked bool
	err := s.with(func(db *sql.DB) error {
		res, err := db.Exec(`UPDATE project_plans SET reported = 1 WHERE project = ? AND agent = ? AND day = ? AND reported = 0`, project, agent, day)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		marked = n == 1
		return nil
	})
	return marked, err
}

func scanPlans(rows *sql.Rows) ([]Plan, error) {
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		var p Plan
		var at int64
		var rep int
		if err := rows.Scan(&p.Project, &p.Agent, &p.Day, &p.Status, &p.Why, &rep, &at); err != nil {
			return nil, err
		}
		p.Reported, p.At = rep == 1, time.Unix(0, at)
		out = append(out, p)
	}
	return out, rows.Err()
}

// PlanOf is a staff member's plan for a day.
func (s *Store) PlanOf(project, agent, day string) (Plan, bool, error) {
	var out []Plan
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT project, agent, day, status, why, reported, at FROM project_plans WHERE project = ? AND agent = ? AND day = ?`, project, agent, day)
		if err != nil {
			return err
		}
		out, err = scanPlans(rows)
		return err
	})
	if err != nil || len(out) == 0 {
		return Plan{}, false, err
	}
	return out[0], true, nil
}

// Plans are a project's plans for a day.
func (s *Store) Plans(project, day string) ([]Plan, error) {
	var out []Plan
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT project, agent, day, status, why, reported, at FROM project_plans WHERE project = ? AND day = ? ORDER BY at`, project, day)
		if err != nil {
			return err
		}
		out, err = scanPlans(rows)
		return err
	})
	return out, err
}

// Log adds a line to a project's journal, and lets go of lines older than JournalDays.
func (s *Store) Log(project, agent, who, kind, text string) (int64, error) {
	text = cut(clean(text), MaxJournalRunes)
	if text == "" {
		return 0, nil
	}
	now := s.now()
	var id int64
	err := s.with(func(db *sql.DB) error {
		res, err := db.Exec(`INSERT INTO project_journal(project, agent, who, day, at, kind, text) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			project, agent, who, DayOf(now), now.UnixNano(), kind, text)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		old := now.AddDate(0, 0, -JournalDays).UnixNano()
		if _, err := db.Exec(`DELETE FROM project_journal WHERE at < ?`, old); err != nil {
			return err
		}
		_, err = db.Exec(`DELETE FROM project_messages WHERE read = 1 AND at < ?`, old)
		return err
	})
	return id, err
}

// Journal is a project's journal from the last days days, newest first, at most 300 lines; agent "" is everyone's.
func (s *Store) Journal(project, agent string, days int) ([]JournalEntry, error) {
	if days < 1 || days > JournalDays {
		days = JournalDays
	}
	from := DayOf(s.now().AddDate(0, 0, -(days - 1)))
	var out []JournalEntry
	err := s.with(func(db *sql.DB) error {
		q := `SELECT id, agent, who, day, at, kind, text, done FROM project_journal WHERE project = ? AND day >= ?`
		args := []any{project, from}
		if agent != "" {
			q += ` AND agent = ?`
			args = append(args, agent)
		}
		rows, err := db.Query(q+` ORDER BY at DESC, id DESC LIMIT 300`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e JournalEntry
			var at int64
			var done int
			if err := rows.Scan(&e.ID, &e.Agent, &e.Who, &e.Day, &at, &e.Kind, &e.Text, &done); err != nil {
				return err
			}
			e.At, e.Done = time.Unix(0, at), done == 1
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

// Questions are a project's questions to the person that have not been answered, oldest first.
func (s *Store) Questions(project string) ([]JournalEntry, error) {
	all, err := s.Journal(project, "", JournalDays)
	if err != nil {
		return nil, err
	}
	var out []JournalEntry
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Kind == EntryQuestion && !all[i].Done {
			out = append(out, all[i])
		}
	}
	return out, nil
}

// Answer marks a question answered and returns it.
func (s *Store) Answer(project string, id int64) (JournalEntry, error) {
	var e JournalEntry
	err := s.with(func(db *sql.DB) error {
		var at int64
		var done int
		err := db.QueryRow(`SELECT id, agent, who, day, at, kind, text, done FROM project_journal WHERE project = ? AND id = ? AND kind = ?`, project, id, EntryQuestion).
			Scan(&e.ID, &e.Agent, &e.Who, &e.Day, &at, &e.Kind, &e.Text, &done)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("there is no such question")
		}
		if err != nil {
			return err
		}
		e.At = time.Unix(0, at)
		_, err = db.Exec(`UPDATE project_journal SET done = 1 WHERE id = ?`, id)
		return err
	})
	return e, err
}

// Instruct sends the person's instruction to staff members (by ID): one, or the whole team (team true). Each reads it
// at the start of its next session.
func (s *Store) Instruct(project string, agents []string, team bool, text string) error {
	text = clean(text)
	switch {
	case text == "":
		return errors.New("say what to tell them")
	case len([]rune(text)) > MaxMessageRunes:
		return fmt.Errorf("an instruction is at most %d characters", MaxMessageRunes)
	case len(agents) == 0:
		return errors.New("there is nobody on the staff to tell")
	}
	at := s.now().UnixNano()
	return s.with(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, a := range agents {
			if _, err := tx.Exec(`INSERT INTO project_messages(project, agent, at, text, team) VALUES(?, ?, ?, ?, ?)`, project, a, at, text, team); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

// TakeUnread is a staff member's unread instructions, oldest first, marked read as they are taken: each is read once.
func (s *Store) TakeUnread(project, agent string) ([]Message, error) {
	var out []Message
	err := s.with(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		rows, err := tx.Query(`SELECT id, agent, at, text, team FROM project_messages WHERE project = ? AND agent = ? AND read = 0 ORDER BY at, id`, project, agent)
		if err != nil {
			return err
		}
		for rows.Next() {
			var m Message
			var at int64
			if err := rows.Scan(&m.ID, &m.Agent, &at, &m.Text, &m.Team); err != nil {
				rows.Close()
				return err
			}
			m.At, m.Read = time.Unix(0, at), true
			out = append(out, m)
		}
		rows.Close()
		if _, err := tx.Exec(`UPDATE project_messages SET read = 1 WHERE project = ? AND agent = ? AND read = 0`, project, agent); err != nil {
			return err
		}
		return tx.Commit()
	})
	return out, err
}

// Messages are a project's instructions, newest first, at most n, read or not.
func (s *Store) Messages(project string, n int) ([]Message, error) {
	if n <= 0 || n > 200 {
		n = 200
	}
	var out []Message
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT id, agent, at, text, team, read FROM project_messages WHERE project = ? ORDER BY at DESC, id DESC LIMIT ?`, project, n)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m Message
			var at int64
			if err := rows.Scan(&m.ID, &m.Agent, &at, &m.Text, &m.Team, &m.Read); err != nil {
				return err
			}
			m.At = time.Unix(0, at)
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

// Notes are the project's shared notes (agent "") or one staff member's own.
func (s *Store) Notes(project, agent string) (string, error) {
	var text string
	err := s.with(func(db *sql.DB) error {
		err := db.QueryRow(`SELECT text FROM project_notes WHERE project = ? AND agent = ?`, project, agent).Scan(&text)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return text, err
}

// AddNote adds one dated line to the project's notes (agent "") or a staff member's own, letting the oldest lines go
// once they are over their size.
func (s *Store) AddNote(project, agent, text string) error {
	text = strings.Join(strings.Fields(clean(text)), " ")
	switch {
	case text == "":
		return errors.New("the note is empty")
	case len([]rune(text)) > MaxNoteRunes:
		return fmt.Errorf("a note is at most %d characters: keep it to what is worth remembering", MaxNoteRunes)
	}
	limit := MaxOwnNotes
	if agent == "" {
		limit = MaxProjectNotes
	}
	return s.with(func(db *sql.DB) error {
		var old string
		if err := db.QueryRow(`SELECT text FROM project_notes WHERE project = ? AND agent = ?`, project, agent).Scan(&old); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		lines := strings.Split(strings.TrimSpace(old), "\n")
		if old == "" {
			lines = nil
		}
		lines = append(lines, "- "+DayOf(s.now())+": "+text)
		for len(lines) > 1 && len(strings.Join(lines, "\n")) > limit {
			lines = lines[1:]
		}
		_, err := db.Exec(`INSERT OR REPLACE INTO project_notes(project, agent, text) VALUES(?, ?, ?)`, project, agent, strings.Join(lines, "\n"))
		return err
	})
}

// ForgetStaff removes what was kept for one staff member who has been let go: its plans, unread instructions and own
// notes. Its journal stays, under the name it had.
func (s *Store) ForgetStaff(project, agent string) error {
	return s.with(func(db *sql.DB) error {
		for _, q := range []string{`DELETE FROM project_plans WHERE project = ? AND agent = ?`, `DELETE FROM project_messages WHERE project = ? AND agent = ?`,
			`DELETE FROM project_notes WHERE project = ? AND agent = ?`, `DELETE FROM project_wishes WHERE project = ? AND agent = ?`,
			`UPDATE project_actions SET status = 'expired', settled = 1 WHERE project = ? AND agent = ? AND status IN ('pending', 'allowed')`} {
			if _, err := db.Exec(q, project, agent); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetNotes replaces the project's notes (agent "") or a staff member's own with what the person wrote. They keep
// their size limit.
func (s *Store) SetNotes(project, agent, text string) error {
	text = strings.TrimSpace(clean(text))
	limit := MaxOwnNotes
	if agent == "" {
		limit = MaxProjectNotes
	}
	if len(text) > limit {
		return fmt.Errorf("notes are at most %d KB", limit/1024)
	}
	return s.with(func(db *sql.DB) error {
		if text == "" {
			_, err := db.Exec(`DELETE FROM project_notes WHERE project = ? AND agent = ?`, project, agent)
			return err
		}
		_, err := db.Exec(`INSERT OR REPLACE INTO project_notes(project, agent, text) VALUES(?, ?, ?)`, project, agent, text)
		return err
	})
}

// MaxWishes is how many things can wait for a staff member's next plan.
const MaxWishes = 10

// Wish is something the person asked a staff member to put in its next plan.
type Wish struct {
	ID   int64     `json:"id"`
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Wish asks a staff member to put something in its next plan. Its next plan session is given it, and it is cleared
// once that plan is set.
func (s *Store) Wish(project, agent, text string) error {
	text = strings.Join(strings.Fields(clean(text)), " ")
	switch {
	case text == "":
		return errors.New("say what to add")
	case len([]rune(text)) > MaxNoteRunes:
		return fmt.Errorf("at most %d characters", MaxNoteRunes)
	}
	return s.with(func(db *sql.DB) error {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM project_wishes WHERE project = ? AND agent = ?`, project, agent).Scan(&n); err != nil {
			return err
		}
		if n >= MaxWishes {
			return fmt.Errorf("%d things already wait for its next plan", MaxWishes)
		}
		_, err := db.Exec(`INSERT INTO project_wishes(project, agent, at, text) VALUES(?, ?, ?, ?)`, project, agent, s.now().UnixNano(), text)
		return err
	})
}

// Wishes are what waits for a staff member's next plan, oldest first.
func (s *Store) Wishes(project, agent string) ([]Wish, error) {
	var out []Wish
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT id, at, text FROM project_wishes WHERE project = ? AND agent = ? ORDER BY id`, project, agent)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w Wish
			var at int64
			if err := rows.Scan(&w.ID, &at, &w.Text); err != nil {
				return err
			}
			w.At = time.Unix(0, at)
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, err
}

// DropWish removes one thing from a staff member's next plan; id 0 removes them all.
func (s *Store) DropWish(project, agent string, id int64) error {
	return s.with(func(db *sql.DB) error {
		if id == 0 {
			_, err := db.Exec(`DELETE FROM project_wishes WHERE project = ? AND agent = ?`, project, agent)
			return err
		}
		_, err := db.Exec(`DELETE FROM project_wishes WHERE project = ? AND agent = ? AND id = ?`, project, agent, id)
		return err
	})
}

// WantsNext is the "Next" list of a report written by report_write.
func WantsNext(report string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(report, "\n") {
		switch {
		case strings.HasSuffix(l, ":") && !strings.HasPrefix(l, "- "):
			in = l == "Next:"
		case in && strings.HasPrefix(l, "- "):
			out = append(out, strings.TrimPrefix(l, "- "))
		}
	}
	return out
}
