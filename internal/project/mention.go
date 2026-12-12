package project

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"

	"talaria/internal/persona"
)

// "@Kai how is the menu going?" written in any of the person's chats (the web page, the phone, Telegram and the rest)
// goes to Kai, in Kai's project's chat, as if it had been written there; Kai's answer is posted there as always, and
// sent back to the chat it was asked from. "@Kai/Chopdesk …" says which project, when two have a Kai.

// Mention is a message that starts with a staff member's name.
type Mention struct {
	Name    string // as written, without the @
	Project string // the project after a slash, or ""
	Text    string // the message
}

// ParseMention reads "@Name message" or "@Name/Project message". A message with nothing after the name is not one.
func ParseMention(text string) (Mention, bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") {
		return Mention{}, false
	}
	head, rest := text[1:], ""
	if i := strings.IndexFunc(head, unicode.IsSpace); i >= 0 {
		head, rest = head[:i], head[i:]
	}
	head = strings.TrimRightFunc(head, func(r rune) bool { return r == ',' || r == ':' || r == ';' || r == '.' || r == '!' || r == '?' })
	name, where, _ := strings.Cut(head, "/")
	rest = strings.TrimSpace(rest)
	if name == "" || rest == "" || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' }) {
		return Mention{}, false
	}
	return Mention{Name: name, Project: where, Text: rest}, true
}

// Addressed is a staff member a mention can mean, with their project.
type Addressed struct {
	Project Project
	Agent   persona.Agent
}

// slugOf is a name as it can be written after the slash: lower case, letters and digits only ("Acme Shoes" is acmeshoes).
func slugOf(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Resolve finds who a mention means among the projects that are not archived. More than one means the person has
// to say which project; none means the message was not for staff (it is the agent's, as written).
func Resolve(m Mention, projects []Project, team func(project string) []persona.Agent) []Addressed {
	var out []Addressed
	for _, p := range projects {
		if p.Status == Archived {
			continue
		}
		if m.Project != "" && !strings.EqualFold(p.ID, m.Project) && slugOf(p.Name) != slugOf(m.Project) {
			continue
		}
		for _, a := range team(p.ID) {
			if strings.EqualFold(a.Name, m.Name) {
				out = append(out, Addressed{Project: p, Agent: a})
			}
		}
	}
	return out
}

// Ambiguous says how to name the project, when a name is on more than one staff.
func Ambiguous(name string, found []Addressed) string {
	var ways []string
	for _, f := range found {
		ways = append(ways, fmt.Sprintf("@%s/%s", f.Agent.Name, slugOf(f.Project.Name)))
	}
	return fmt.Sprintf("More than one project has %s on its staff. Say which: %s, then your message.", name, strings.Join(ways, " or "))
}

// Origin is a chat that asked a staff member something, and waits for the answer there.
type Origin struct {
	Gateway string
	ChatID  int64
}

// routeKeep is how long a chat waits for an answer it asked a staff member for.
const routeKeep = 48 * time.Hour

// AnswerTo records that the answer a staff member owes goes to a chat too.
func (s *Store) AnswerTo(project, agent string, o Origin) error {
	return s.with(func(db *sql.DB) error {
		_, err := db.Exec(`INSERT OR REPLACE INTO project_chat_route(project, agent, gateway, chat_id, at) VALUES(?, ?, ?, ?, ?)`,
			project, agent, o.Gateway, o.ChatID, s.now().UnixNano())
		return err
	})
}

// TakeAnswerTo are the chats waiting for a staff member's answer, which are then let go: an answer goes to each once.
func (s *Store) TakeAnswerTo(project, agent string) ([]Origin, error) {
	var out []Origin
	err := s.with(func(db *sql.DB) error {
		rows, err := db.Query(`SELECT gateway, chat_id FROM project_chat_route WHERE project = ? AND agent = ? AND at >= ?`,
			project, agent, s.now().Add(-routeKeep).UnixNano())
		if err != nil {
			return err
		}
		for rows.Next() {
			var o Origin
			if err := rows.Scan(&o.Gateway, &o.ChatID); err != nil {
				rows.Close()
				return err
			}
			out = append(out, o)
		}
		rows.Close()
		_, err = db.Exec(`DELETE FROM project_chat_route WHERE (project = ? AND agent = ?) OR at < ?`, project, agent, s.now().Add(-routeKeep).UnixNano())
		return err
	})
	return out, err
}

// Mentionable is a staff member as the person can write to them from any chat.
type Mentionable struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role,omitempty"`
	Project     string `json:"project"`
	ProjectName string `json:"project_name"`
	// Write is what to type: "@Kai", or "@Kai/chopdesk" when the name alone would mean someone else too (another
	// project's Kai, or one of the person's own saved agents).
	Write string `json:"write"`
}

// Mentionables are the staff of the projects that are not archived, and not paused, each with what to type.
func Mentionables(projects []Project, team func(project string) []persona.Agent, own []string) []Mentionable {
	count := map[string]int{}
	for _, n := range own {
		count[strings.ToLower(n)] += 2 // the person's own agent keeps the bare name
	}
	var out []Mentionable
	for _, p := range projects {
		if p.Status == Archived {
			continue
		}
		for _, a := range team(p.ID) {
			if a.Paused {
				continue
			}
			count[strings.ToLower(a.Name)]++
			out = append(out, Mentionable{ID: a.ID, Name: a.Name, Role: a.Role, Project: p.ID, ProjectName: p.Name})
		}
	}
	for i, m := range out {
		out[i].Write = "@" + m.Name
		if count[strings.ToLower(m.Name)] > 1 {
			out[i].Write += "/" + slugOf(m.ProjectName)
		}
	}
	return out
}
