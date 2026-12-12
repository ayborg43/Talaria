package project

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// "Needs you": when a staff member's task wants to do something that needs the person's approval (send a mail, post,
// push code, pay), the call is not run and not lost. It is kept exactly as asked, the task carries on with what it can,
// and the person allows or refuses it on the project's page. An allowed call is run later exactly as it was kept, by
// itself, without asking a model again; a refused one is told to the staff member. Nothing kept is run after a week.

// Action statuses.
const (
	ActionPending = "pending" // waits for the person
	ActionAllowed = "allowed" // allowed, waiting for room to run
	ActionRunning = "running"
	ActionDone    = "done"
	ActionFailed  = "failed"
	ActionRefused = "refused"
	ActionExpired = "expired"
)

// SessionAction is the background task that carries out an allowed action.
const SessionAction = "action"

// Limits: how many can wait at once in a project, how long one may wait, and how long a settled one is kept.
const (
	MaxPendingActions = 20
	ActionWait        = 7 * 24 * time.Hour
	actionKeep        = 30 * 24 * time.Hour
	maxActionArgs     = 32 << 10
)

// Action is one call that waits for, or had, the person's approval.
type Action struct {
	ID      int64     `json:"id"`
	Project string    `json:"project"`
	Agent   string    `json:"agent"` // the staff member's ID
	Who     string    `json:"who"`   // its name when it asked
	Card    string    `json:"card,omitempty"`
	Tool    string    `json:"tool"`
	Args    string    `json:"args"`
	Shown   string    `json:"shown"` // what the call will do, as the person is shown it
	Why     string    `json:"why,omitempty"`
	Flagged bool      `json:"flagged,omitempty"` // asked after reading outside content
	At      time.Time `json:"at"`
	Status  string    `json:"status"`
	Result  string    `json:"result,omitempty"`
	Settled time.Time `json:"settled,omitzero"`
	Post    string    `json:"post,omitempty"`     // for the page: a post's words, which the person may change before allowing it (not stored)
	PostAdd string    `json:"post_add,omitempty"` // for the page: what goes out after them, which is not changed there (its link)
	// PostImage is, for the page, the kept picture that goes with a post, by its file id.
	PostImage string `json:"post_image,omitempty"`
}

const actionCols = `id, project, agent, who, card, tool, args, shown, why, flagged, at, status, result, settled`

func scanActions(rows *sql.Rows) ([]Action, error) {
	defer rows.Close()
	var out []Action
	for rows.Next() {
		var a Action
		var at, settled int64
		if err := rows.Scan(&a.ID, &a.Project, &a.Agent, &a.Who, &a.Card, &a.Tool, &a.Args, &a.Shown, &a.Why, &a.Flagged, &at, &a.Status, &a.Result, &settled); err != nil {
			return nil, err
		}
		a.At = time.Unix(0, at)
		if settled > 0 {
			a.Settled = time.Unix(0, settled)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Ask keeps a call for the person's approval. A call the same staff member already asked for, with the same arguments,
// that still waits is not kept twice: dup says so.
func (s *Store) Ask(a Action) (kept Action, dup bool, err error) {
	if len(a.Args) > maxActionArgs {
		return a, false, errors.New("its arguments are too long to keep for approval")
	}
	a.Shown, a.Why = cut(a.Shown, 4000), cut(a.Why, 600)
	err = s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT `+actionCols+` FROM project_actions WHERE project = ? AND agent = ? AND tool = ? AND args = ? AND status = ?`, a.Project, a.Agent, a.Tool, a.Args, ActionPending)
		if err != nil {
			return err
		}
		same, err := scanActions(rows)
		if err != nil {
			return err
		}
		if len(same) > 0 {
			kept, dup = same[0], true
			return nil
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM project_actions WHERE project = ? AND status = ?`, a.Project, ActionPending).Scan(&n); err != nil {
			return err
		}
		if n >= MaxPendingActions {
			return fmt.Errorf("%d requests already wait for the person's approval on this project", MaxPendingActions)
		}
		a.At, a.Status = s.now(), ActionPending
		res, err := db.Exec(`INSERT INTO project_actions(project, agent, who, card, tool, args, shown, why, flagged, at, status, result, settled) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0)`,
			a.Project, a.Agent, a.Who, a.Card, a.Tool, a.Args, a.Shown, a.Why, a.Flagged, a.At.UnixNano(), a.Status)
		if err != nil {
			return err
		}
		a.ID, _ = res.LastInsertId()
		kept = a
		// Settled requests are kept a month, for the page's record.
		_, err = db.Exec(`DELETE FROM project_actions WHERE project = ? AND status NOT IN (?, ?, ?) AND settled < ?`, a.Project, ActionPending, ActionAllowed, ActionRunning, s.now().Add(-actionKeep).UnixNano())
		return err
	})
	return kept, dup, err
}

// Actions are a project's requests: those that wait (or were allowed and wait to run) first, oldest first, then the
// settled ones of the last week, newest first.
func (s *Store) Actions(project string) ([]Action, error) {
	var out []Action
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT `+actionCols+` FROM project_actions WHERE project = ? AND status IN (?, ?, ?) ORDER BY id`, project, ActionPending, ActionAllowed, ActionRunning)
		if err != nil {
			return err
		}
		open, err := scanActions(rows)
		if err != nil {
			return err
		}
		rows, err = db.Query(`SELECT `+actionCols+` FROM project_actions WHERE project = ? AND status NOT IN (?, ?, ?) AND settled >= ? ORDER BY settled DESC LIMIT 20`,
			project, ActionPending, ActionAllowed, ActionRunning, s.now().Add(-7*24*time.Hour).UnixNano())
		if err != nil {
			return err
		}
		done, err := scanActions(rows)
		out = append(open, done...)
		return err
	})
	return out, err
}

// ActionOf is one request.
func (s *Store) ActionOf(project string, id int64) (Action, error) {
	var out []Action
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT `+actionCols+` FROM project_actions WHERE project = ? AND id = ?`, project, id)
		if err != nil {
			return err
		}
		out, err = scanActions(rows)
		return err
	})
	if err == nil && len(out) == 0 {
		err = errors.New("there is no such request on this project")
	}
	if err != nil {
		return Action{}, err
	}
	return out[0], nil
}

// Settle moves a request from one status to the next, and says whether it was in the status expected: a request is
// allowed, run or refused once.
func (s *Store) Settle(project string, id int64, from, to, result string) (bool, error) {
	var ok bool
	err := s.with(func(db *sql.DB) error {
		settled := int64(0)
		if to != ActionAllowed && to != ActionRunning {
			settled = s.now().UnixNano()
		}
		res, err := db.Exec(`UPDATE project_actions SET status = ?, result = ?, settled = ? WHERE project = ? AND id = ? AND status = ?`, to, cut(result, 4000), settled, project, id, from)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		ok = n == 1
		return nil
	})
	return ok, err
}

// Amend changes what a request that still waits will do, when the person edits it before allowing it (a post's
// words). It says whether the request still waited.
func (s *Store) Amend(project string, id int64, args, shown string) (bool, error) {
	if len(args) > maxActionArgs {
		return false, errors.New("that is too long to keep")
	}
	var ok bool
	err := s.with(func(db *sql.DB) error {
		res, err := db.Exec(`UPDATE project_actions SET args = ?, shown = ? WHERE project = ? AND id = ? AND status = ?`, args, cut(shown, 4000), project, id, ActionPending)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		ok = n == 1
		return nil
	})
	return ok, err
}

// Allowed are the requests that were allowed and wait for room to run, across projects, oldest first.
func (s *Store) Allowed() ([]Action, error) {
	var out []Action
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT `+actionCols+` FROM project_actions WHERE status = ? ORDER BY id`, ActionAllowed)
		if err != nil {
			return err
		}
		out, err = scanActions(rows)
		return err
	})
	return out, err
}

// Expire lets go of requests that have waited longer than ActionWait, and those left running by a stop (they are
// marked failed: whether they happened is not known). It returns the ones that expired, for the staff to be told.
func (s *Store) Expire(now time.Time) ([]Action, error) {
	var out []Action
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT `+actionCols+` FROM project_actions WHERE status = ? AND at < ?`, ActionPending, now.Add(-ActionWait).UnixNano())
		if err != nil {
			return err
		}
		if out, err = scanActions(rows); err != nil {
			return err
		}
		if _, err = db.Exec(`UPDATE project_actions SET status = ?, settled = ? WHERE status = ? AND at < ?`, ActionExpired, now.UnixNano(), ActionPending, now.Add(-ActionWait).UnixNano()); err != nil {
			return err
		}
		// One still marked running a day after it could last have been allowed was cut off by a stop.
		_, err = db.Exec(`UPDATE project_actions SET status = ?, result = ?, settled = ? WHERE status = ? AND at < ?`, ActionFailed,
			"stopped part way: whether it happened is not known", now.UnixNano(), ActionRunning, now.Add(-ActionWait-24*time.Hour).UnixNano())
		return err
	})
	return out, err
}

// WaitingNote is what a staff member's task is told when a call is kept for approval.
func WaitingNote(dup bool) string {
	head := "This needs the approval of the person who runs the project, so it has not been done. It has been put on the project's Needs you list exactly as you asked; if they allow it, it is carried out as it is, later."
	if dup {
		head = "This same request already waits on the project's Needs you list."
	}
	return head + " Do not look for another way to do the same thing. Carry on with what you can without it, and say in your result what waits for approval."
}

// Describe is a request in one line, for the journal and for telling staff.
func (a Action) Describe() string {
	s := strings.Join(strings.Fields(a.Shown), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return a.Tool + ": " + s
}

// Waiting are a project's requests that wait for the person, oldest first.
func (s *Store) Waiting(project string) ([]Action, error) {
	all, err := s.Actions(project)
	var out []Action
	for _, a := range all {
		if a.Status == ActionPending {
			out = append(out, a)
		}
	}
	return out, err
}

// Decide allows or refuses a request that waits, writes it in the journal, and, when it is refused, tells the staff
// member why. edited is a post's words as the person changed them before allowing it ("" when not changed): the
// request must already have been amended to them. An allowed request is run when there is room.
func (s *Store) Decide(project string, id int64, allow bool, why, edited string) (Action, error) {
	act, err := s.ActionOf(project, id)
	if err != nil {
		return act, err
	}
	to := ActionAllowed
	if !allow {
		to = ActionRefused
	}
	if ok, err := s.Settle(project, id, ActionPending, to, ""); err != nil {
		return act, err
	} else if !ok {
		return act, errors.New("that request no longer waits: it was answered already or let go")
	}
	act.Status = to
	why = strings.TrimSpace(why)
	switch {
	case allow && edited != "":
		s.Log(project, act.Agent, "you", EntryAction, "Allowed, with your changes: "+act.Describe())
		s.Instruct(project, []string{act.Agent}, false, "The person changed your post before allowing it. It goes out as they wrote it:\n"+edited)
	case allow:
		s.Log(project, act.Agent, "you", EntryAction, "Allowed: "+act.Describe())
	default:
		text := "Not allowed: " + act.Describe()
		tell := "The person did not allow your request, so it will not be done: " + act.Describe() + "\nDo not look for another way to do the same thing."
		if why != "" {
			text += "\nWhy: " + why
			tell += "\nWhy: " + why
		}
		s.Log(project, act.Agent, "you", EntryAction, text)
		s.Instruct(project, []string{act.Agent}, false, tell)
	}
	return act, nil
}

// WaitingLine is a waiting request in a line or two, for a chat: its number, who asked, what it does and why.
func (a Action) WaitingLine() string {
	line := fmt.Sprintf("#%d · %s · %s · asked %s", a.ID, a.Who, a.Describe(), a.At.Format("Jan 2 15:04"))
	if w := strings.Join(strings.Fields(a.Why), " "); w != "" {
		line += "\n  why: " + w
	}
	if a.Flagged {
		line += "\n  (asked after reading something from outside: check it is what you want)"
	}
	return line
}
