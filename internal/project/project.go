// Package project keeps the user's projects: a piece of work with its own brief, board, folder and daily budget, such
// as one startup.
//
// A project is a chat of its own on the web gateway. The board, background tasks, the limit on tasks at once and run
// records are all kept by (gateway, chat), so giving each project its own chat ID keeps all of them apart without
// teaching each one about projects. What a project's tasks report goes to its feed, not to the user's conversation.
package project

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, shared with the sessions history

	"talaria/internal/persona"
)

// Gateway is the chat service projects live on.
const Gateway = "web"

// ChatBase is where project chat IDs start. The web app's own conversation is chat 1, so they can never meet.
const ChatBase int64 = 1_000_000

// Statuses.
const (
	Active   = "active"
	Paused   = "paused"   // nothing of it starts; what is running finishes
	Archived = "archived" // put away: paused, and listed apart
)

// Limits.
const (
	MaxProjects   = 10
	MaxNameRunes  = 60
	MaxBriefRunes = 4000
	MaxRunning    = 16 // tasks at once in one project, at most; the gateway's own limit on background work is the real bound
	MaxFeed       = 100
	MaxFeedRunes  = 4000
	// MaxSpendPerDay is a sanity bound on the daily limit, in dollars, so a slip of the keyboard does not allow a fortune.
	MaxSpendPerDay = 1000
)

// Project is one project.
type Project struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Brief  string `json:"brief,omitempty"` // what it is, its goals, what is off-limits
	ChatID int64  `json:"chat_id"`
	Status string `json:"status"`
	// SpendPerDay is the most its work may cost in a day, in dollars. It is required: work nobody watches needs a limit.
	SpendPerDay float64 `json:"spend_per_day"`
	// Running is how many of its tasks may run at once, 1 to MaxRunning.
	Running int `json:"running"`
	// Hours are its working hours: its staff plan at the start and report at the end, and their cards run only
	// within them. Unset (an older project) is persona.DefaultHours.
	Hours persona.Hours `json:"hours"`
	// AutoPlan starts its staff's plans without waiting for approval.
	AutoPlan bool `json:"auto_plan,omitempty"`
	// Lead is the staff member (by ID) who plans first and may suggest cards to the others; "" is no lead.
	Lead    string    `json:"lead,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

// WorkHours are its hours, or the default when it has none yet.
func (p Project) WorkHours() persona.Hours {
	if p.Hours.Start == "" {
		return persona.DefaultHours
	}
	return p.Hours
}

// HoursOf are a staff member's hours: its own, or its project's.
func (p Project) HoursOf(a persona.Agent) persona.Hours {
	if a.Hours != nil {
		return *a.Hours
	}
	return p.WorkHours()
}

// Folder is the project's folder, relative to the working folder of wherever its tasks run.
func (p Project) Folder() string { return filepath.Join("projects", p.ID) }

// Entry is one thing a project's work reported.
type Entry struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Store keeps projects in the shared database. It is read afresh on every call, like the other stores, so a
// short-lived process and the gateway see the same projects.
type Store struct {
	Path string
	Now  func() time.Time

	mu sync.Mutex
}

const schema = `
CREATE TABLE IF NOT EXISTS projects(
	id TEXT PRIMARY KEY,
	chat_id INTEGER NOT NULL UNIQUE,
	data TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS project_feed(
	project TEXT NOT NULL,
	at INTEGER NOT NULL,
	text TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS project_feed_at ON project_feed(project, at);
CREATE TABLE IF NOT EXISTS project_meta(
	key TEXT PRIMARY KEY,
	value INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS project_plans(
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	day TEXT NOT NULL,
	status TEXT NOT NULL,
	why TEXT NOT NULL DEFAULT '',
	reported INTEGER NOT NULL DEFAULT 0,
	at INTEGER NOT NULL,
	PRIMARY KEY(project, agent, day)
);
CREATE TABLE IF NOT EXISTS project_journal(
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	who TEXT NOT NULL,
	day TEXT NOT NULL,
	at INTEGER NOT NULL,
	kind TEXT NOT NULL,
	text TEXT NOT NULL,
	done INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS project_journal_day ON project_journal(project, day);
CREATE TABLE IF NOT EXISTS project_messages(
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	at INTEGER NOT NULL,
	text TEXT NOT NULL,
	team INTEGER NOT NULL DEFAULT 0,
	read INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS project_messages_to ON project_messages(project, agent, read);
CREATE TABLE IF NOT EXISTS project_notes(
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	text TEXT NOT NULL,
	PRIMARY KEY(project, agent)
);
CREATE TABLE IF NOT EXISTS project_actions(
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	who TEXT NOT NULL,
	card TEXT NOT NULL DEFAULT '',
	tool TEXT NOT NULL,
	args TEXT NOT NULL,
	shown TEXT NOT NULL,
	why TEXT NOT NULL DEFAULT '',
	flagged INTEGER NOT NULL DEFAULT 0,
	at INTEGER NOT NULL,
	status TEXT NOT NULL,
	result TEXT NOT NULL DEFAULT '',
	settled INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS project_actions_status ON project_actions(project, status);
CREATE TABLE IF NOT EXISTS project_chat_wait(
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	at INTEGER NOT NULL,
	PRIMARY KEY(project, agent)
);
CREATE TABLE IF NOT EXISTS project_chat_route(
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	gateway TEXT NOT NULL,
	chat_id INTEGER NOT NULL,
	at INTEGER NOT NULL,
	PRIMARY KEY(project, agent, gateway, chat_id)
);
CREATE TABLE IF NOT EXISTS project_wishes(
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project TEXT NOT NULL,
	agent TEXT NOT NULL,
	at INTEGER NOT NULL,
	text TEXT NOT NULL
);
`

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) db() (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return nil, err
	}
	if f, err := os.OpenFile(s.Path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close()
	}
	os.Chmod(s.Path, 0o600)
	db, err := sql.Open("sqlite", s.Path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func newID() string {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "p" + hex.EncodeToString(b[:])
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s))
}

// Check cleans a project's text and says what is wrong with it.
func Check(p Project) (Project, error) {
	p.Name, p.Brief = squash(p.Name), clean(p.Brief)
	if p.Status == "" {
		p.Status = Active
	}
	if p.Running == 0 {
		p.Running = 2
	}
	if p.Hours.Start == "" && p.Hours.End == "" {
		p.Hours = persona.DefaultHours
	}
	h, err := p.Hours.Check()
	if err != nil {
		return p, err
	}
	p.Hours = h
	switch {
	case p.Name == "":
		return p, errors.New("a project needs a name")
	case len([]rune(p.Name)) > MaxNameRunes:
		return p, fmt.Errorf("the name is longer than %d characters", MaxNameRunes)
	case len([]rune(p.Brief)) > MaxBriefRunes:
		return p, fmt.Errorf("the brief is longer than %d characters", MaxBriefRunes)
	case !slices.Contains([]string{Active, Paused, Archived}, p.Status):
		return p, fmt.Errorf("a project is %s, %s or %s", Active, Paused, Archived)
	case p.SpendPerDay <= 0:
		return p, errors.New("a project needs a daily spending limit: its work runs while nobody watches")
	case p.SpendPerDay > MaxSpendPerDay:
		return p, fmt.Errorf("the daily limit is more than $%d: set it lower", MaxSpendPerDay)
	case p.Running < 1 || p.Running > MaxRunning:
		return p, fmt.Errorf("between 1 and %d of its tasks may run at once", MaxRunning)
	}
	return p, nil
}

func put(exec func(string, ...any) (sql.Result, error), p Project) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = exec(`INSERT OR REPLACE INTO projects(id, chat_id, data) VALUES(?, ?, ?)`, p.ID, p.ChatID, string(raw))
	return err
}

func scan(rows *sql.Rows) ([]Project, error) {
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p Project
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Add makes a project. Its chat ID is one more than any project ever had, so a removed project's board and runs can
// never turn up in a new one.
func (s *Store) Add(p Project) (Project, error) {
	p.Status = Active
	p, err := Check(p)
	if err != nil {
		return p, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return p, err
	}
	defer db.Close()
	all, err := list(db)
	if err != nil {
		return p, err
	}
	open := 0
	for _, o := range all {
		if o.Status != Archived {
			open++
		}
		if strings.EqualFold(o.Name, p.Name) {
			return p, fmt.Errorf("there is already a project called %q", o.Name)
		}
	}
	if open >= MaxProjects {
		return p, fmt.Errorf("there are already %d projects (the most is %d): archive one first", open, MaxProjects)
	}
	var top sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(chat_id) FROM projects`).Scan(&top); err != nil {
		return p, err
	}
	var used sql.NullInt64 // the highest chat ever handed out, kept even after its project is removed
	db.QueryRow(`SELECT value FROM project_meta WHERE key = 'last_chat'`).Scan(&used)
	next := max(ChatBase, top.Int64, used.Int64) + 1
	now := s.now()
	p.ID, p.ChatID, p.Created, p.Updated = newID(), next, now, now
	tx, err := db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if err := put(tx.Exec, p); err != nil {
		return p, err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO project_meta(key, value) VALUES('last_chat', ?)`, next); err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func list(db *sql.DB) ([]Project, error) {
	rows, err := db.Query(`SELECT data FROM projects ORDER BY chat_id`)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

// List is every project, oldest first.
func (s *Store) List() ([]Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return list(db)
}

// ErrNoProject is what a project that does not exist gets.
var ErrNoProject = errors.New("there is no such project")

func get(db *sql.DB, where string, arg any) (Project, error) {
	rows, err := db.Query(`SELECT data FROM projects WHERE `+where, arg)
	if err != nil {
		return Project{}, err
	}
	ps, err := scan(rows)
	if err != nil {
		return Project{}, err
	}
	if len(ps) == 0 {
		return Project{}, ErrNoProject
	}
	return ps[0], nil
}

// Get is one project by ID.
func (s *Store) Get(id string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return Project{}, err
	}
	defer db.Close()
	return get(db, `id = ?`, strings.TrimSpace(id))
}

// ByChat is the project that owns a chat, if any. Only the web gateway has projects.
func (s *Store) ByChat(gateway string, chatID int64) (Project, bool) {
	if s == nil || gateway != Gateway || chatID <= ChatBase {
		return Project{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return Project{}, false
	}
	defer db.Close()
	p, err := get(db, `chat_id = ?`, chatID)
	return p, err == nil
}

// Update changes a project's name, brief, limit, number of tasks at once and status. Its ID and chat stay.
func (s *Store) Update(id string, f func(*Project)) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return Project{}, err
	}
	defer db.Close()
	p, err := get(db, `id = ?`, strings.TrimSpace(id))
	if err != nil {
		return p, err
	}
	before := p
	f(&p)
	p.ID, p.ChatID, p.Created = before.ID, before.ChatID, before.Created
	if p, err = Check(p); err != nil {
		return before, err
	}
	if !strings.EqualFold(p.Name, before.Name) {
		all, err := list(db)
		if err != nil {
			return before, err
		}
		for _, o := range all {
			if o.ID != p.ID && strings.EqualFold(o.Name, p.Name) {
				return before, fmt.Errorf("there is already a project called %q", o.Name)
			}
		}
	}
	if before.Status == Archived && p.Status != Archived {
		all, err := list(db)
		if err != nil {
			return before, err
		}
		open := 0
		for _, o := range all {
			if o.Status != Archived {
				open++
			}
		}
		if open >= MaxProjects {
			return before, fmt.Errorf("there are already %d open projects: archive another first", open)
		}
	}
	p.Updated = s.now()
	return p, put(db.Exec, p)
}

// Delete removes an archived project and its feed. The caller removes its board first: a project is archived, and
// emptied, before it can go.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return err
	}
	defer db.Close()
	p, err := get(db, `id = ?`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if p.Status != Archived {
		return errors.New("archive the project first")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
		return err
	}
	for _, t := range []string{"project_feed", "project_plans", "project_journal", "project_messages", "project_notes", "project_wishes", "project_actions"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE project = ?`, p.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Report adds what one of a project's tasks reported to its feed, keeping the newest MaxFeed.
func (s *Store) Report(id, text string) error {
	text = clean(text)
	if text == "" {
		return nil
	}
	if r := []rune(text); len(r) > MaxFeedRunes {
		text = string(r[:MaxFeedRunes-1]) + "…"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO project_feed(project, at, text) VALUES(?, ?, ?)`, id, s.now().UnixNano(), text); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM project_feed WHERE project = ? AND at NOT IN (SELECT at FROM project_feed WHERE project = ? ORDER BY at DESC LIMIT ?)`, id, id, MaxFeed); err != nil {
		return err
	}
	return tx.Commit()
}

// Feed is a project's newest reports, newest first, at most n.
func (s *Store) Feed(id string, n int) ([]Entry, error) {
	if n <= 0 || n > MaxFeed {
		n = MaxFeed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.db()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT at, text FROM project_feed WHERE project = ? ORDER BY at DESC LIMIT ?`, id, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var at int64
		var e Entry
		if err := rows.Scan(&at, &e.Text); err != nil {
			return nil, err
		}
		e.At = time.Unix(0, at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Line is a project as one line of text.
func Line(p Project) string {
	s := fmt.Sprintf("%s | %s | %s | limit $%.2f a day | %d task(s) at once", p.ID, p.Name, p.Status, p.SpendPerDay, p.Running)
	if p.Brief != "" {
		b := strings.Join(strings.Fields(p.Brief), " ")
		if r := []rune(b); len(r) > 160 {
			b = string(r[:159]) + "…"
		}
		s += "\n    " + b
	}
	return s
}
