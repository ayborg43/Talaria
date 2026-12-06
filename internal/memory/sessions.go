package memory

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite" // pure-Go driver, FTS5 included
)

const schema = `
CREATE TABLE IF NOT EXISTS sessions(
	id TEXT PRIMARY KEY,
	started_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS messages(
	id INTEGER PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id),
	role TEXT NOT NULL,
	content TEXT NOT NULL,
	ts INTEGER NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(content, content='messages', content_rowid='id');
CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
	INSERT INTO messages_fts(rowid, content) VALUES (new.id, new.content);
END;
`

// Sessions is the full-text-searchable history of past conversations.
type Sessions struct {
	db *sql.DB
}

// Hit is one search result.
type Hit struct {
	SessionID string
	Role      string
	When      time.Time
	Snippet   string
}

func OpenSessions(path string) (*Sessions, error) {
	// Created owner-only before SQLite does it with the default mode: the history is every
	// conversation, and its write-ahead log takes the same mode.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close()
	}
	os.Chmod(path, 0o600)
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	// Whose conversation a session was, so one chat cannot search another's. Added to databases
	// made before there was an owner; sessions from then belong to no chat, and only the command line sees them.
	var has int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('sessions') WHERE name = 'owner'`).Scan(&has); err == nil && has == 0 {
		if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN owner TEXT NOT NULL DEFAULT ''`); err != nil {
			db.Close()
			return nil, err
		}
	}
	// Whether a person was typing in a session, or a scheduled job, watch or webhook was: what a note may be
	// resting on is the first kind only, because the "user" messages of the second are prompts and whatever
	// a service returned. Sessions from before this was recorded count as typed, as they did until now.
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('sessions') WHERE name = 'person'`).Scan(&has); err == nil && has == 0 {
		if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN person INTEGER NOT NULL DEFAULT 1`); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Sessions{db: db}, nil
}

func (s *Sessions) Close() error { return s.db.Close() }

// Start records a new session and returns its id.
func (s *Sessions) Start() (string, error) { return s.StartFor("") }

// StartFor records a new session for an owner, such as "discord:123": only a search made for
// that owner (or one made for no owner, which is the local command line) will find it. A person is typing in it.
func (s *Sessions) StartFor(owner string) (string, error) { return s.StartAs(owner, true) }

// StartAs is StartFor that says whether a person is typing in the session (false for a job, a watch or
// anything else that runs on its own, whose "user" messages are not the person's words).
func (s *Sessions) StartAs(owner string, person bool) (string, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	id := now.Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
	p := 0
	if person {
		p = 1
	}
	_, err := s.db.Exec(`INSERT INTO sessions(id, started_at, owner, person) VALUES (?, ?, ?, ?)`, id, now.Unix(), owner, p)
	return id, err
}

// maxSaid bounds how many of a person's messages are read to check a quote: text only, so a few hundred
// kilobytes at most, and gone when the check is.
const maxSaid = 150

// PersonSaid is what the person behind an owner has typed lately, newest first: their messages in
// conversations they were typing in, never a job's prompt. A note's quote is looked for here.
func (s *Sessions) PersonSaid(owner string) ([]string, error) {
	return s.said(`SELECT m.content FROM messages m JOIN sessions s ON s.id = m.session_id
		WHERE m.role = 'user' AND s.person = 1 AND s.owner = ? ORDER BY m.id DESC LIMIT ?`, owner, maxSaid)
}

// PersonSaidSince is PersonSaid for every owner since a time, for the review that reads all of them.
func (s *Sessions) PersonSaidSince(since time.Time) ([]string, error) {
	return s.said(`SELECT m.content FROM messages m JOIN sessions s ON s.id = m.session_id
		WHERE m.role = 'user' AND s.person = 1 AND s.started_at >= ? ORDER BY m.id DESC LIMIT ?`, since.Unix(), maxSaid*3)
}

func (s *Sessions) said(query string, args ...any) ([]string, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Add stores one message. Empty content is ignored.
func (s *Sessions) Add(sessionID, role, content string) error {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO messages(session_id, role, content, ts) VALUES (?, ?, ?, ?)`,
		sessionID, role, content, time.Now().Unix())
	return err
}

// Search finds messages matching any word in query, best matches first,
// skipping the session named by exclude (usually the live one).
func (s *Sessions) Search(query string, limit int, exclude string) ([]Hit, error) {
	return s.SearchFor("", query, limit, exclude)
}

// Since returns the conversations started at or after since, oldest first, with
// their messages as text: what a memory review reads. It is bounded in both
// conversations and characters, so one long chat cannot crowd out the rest.
func (s *Sessions) Since(since time.Time, maxSessions, maxChars int) ([]SessionText, error) {
	if maxSessions <= 0 || maxSessions > 20 {
		maxSessions = 8
	}
	if maxChars <= 0 || maxChars > 40000 {
		maxChars = 12000
	}
	rows, err := s.db.Query(`SELECT id, started_at FROM sessions WHERE started_at >= ? ORDER BY started_at LIMIT ?`,
		since.Unix(), maxSessions)
	if err != nil {
		return nil, err
	}
	type head struct {
		id string
		at time.Time
	}
	var heads []head
	for rows.Next() {
		var id string
		var ts int64
		if err := rows.Scan(&id, &ts); err != nil {
			rows.Close()
			return nil, err
		}
		heads = append(heads, head{id: id, at: time.Unix(ts, 0)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var out []SessionText
	left := maxChars
	for _, h := range heads {
		msgs, err := s.db.Query(`SELECT role, content FROM messages WHERE session_id = ? ORDER BY id`, h.id)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		for msgs.Next() {
			var role, content string
			if err := msgs.Scan(&role, &content); err != nil {
				msgs.Close()
				return nil, err
			}
			line := role + ": " + strings.Join(strings.Fields(content), " ")
			if len(line) > 1200 {
				line = line[:1200] + "…"
			}
			if len(line)+1 > left {
				break
			}
			left -= len(line) + 1
			b.WriteString(line)
			b.WriteByte('\n')
		}
		msgs.Close()
		if b.Len() == 0 {
			continue
		}
		out = append(out, SessionText{ID: h.id, Started: h.at, Text: b.String()})
	}
	return out, nil
}

// Recent returns the latest contents of one session and role, newest first,
// so a tool can leave out what was already said. A non-positive limit reads
// a small, bounded number.
func (s *Sessions) Recent(sessionID, role string, limit int) ([]string, error) {
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	rows, err := s.db.Query(
		`SELECT content FROM messages WHERE session_id = ? AND role = ? ORDER BY id DESC LIMIT ?`,
		sessionID, role, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SearchFor searches what an owner may see: their own sessions. For no owner (the command line, which
// is the person who runs Talaria) it is all of them.
func (s *Sessions) SearchFor(owner, query string, limit int, exclude string) ([]Hit, error) {
	terms := strings.FieldsFunc(query, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(terms) == 0 {
		return nil, errors.New("query has no searchable words")
	}
	for i, t := range terms {
		terms[i] = `"` + t + `"` // quoting sidesteps FTS5 operator syntax
	}
	if limit <= 0 || limit > 20 {
		limit = 5
	}

	rows, err := s.db.Query(`
		SELECT m.session_id, m.role, m.ts, snippet(messages_fts, 0, '[', ']', '…', 24)
		FROM messages_fts JOIN messages m ON m.id = messages_fts.rowid
		WHERE messages_fts MATCH ? AND m.session_id != ?
		  AND (? = '' OR m.session_id IN (SELECT id FROM sessions WHERE owner = ?))
		ORDER BY bm25(messages_fts) LIMIT ?`,
		strings.Join(terms, " OR "), exclude, owner, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hits []Hit
	for rows.Next() {
		var h Hit
		var ts int64
		if err := rows.Scan(&h.SessionID, &h.Role, &ts, &h.Snippet); err != nil {
			return nil, err
		}
		h.When = time.Unix(ts, 0)
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// Snapshot writes a consistent copy of the history database at src to dst
// (which must not exist), even while another process is writing to it.
func Snapshot(src, dst string) error {
	db, err := sql.Open("sqlite", src+"?_pragma=busy_timeout(5000)&mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("VACUUM INTO ?", dst)
	return err
}

// Prune forgets every message older than before, and the sessions left with none, and says how many messages went.
// The search index is kept in step: it holds the text of each message separately, so each row is removed from it too.
func (s *Sessions) Prune(before time.Time) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	cut := before.Unix()
	if _, err := tx.Exec(`INSERT INTO messages_fts(messages_fts, rowid, content) SELECT 'delete', id, content FROM messages WHERE ts < ?`, cut); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`DELETE FROM messages WHERE ts < ?`, cut)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE id NOT IN (SELECT DISTINCT session_id FROM messages) AND started_at < ?`, cut); err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), tx.Commit()
}
