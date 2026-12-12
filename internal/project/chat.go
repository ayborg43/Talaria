package project

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"talaria/internal/kanban"
	"talaria/internal/persona"
)

// A project's chat is its journal seen as a conversation: the staff's plans, results and reports as they happen, with
// what the person writes in it and what staff answer. A message goes to one staff member or to all of them; each one
// it is for answers in a short session of its own, started as soon as the project has room, whatever its hours.
// Answering never starts work: anything asked for goes into the staff member's next plan, which the person approves
// as usual.

const (
	EntryChat   = "chat"   // the person wrote in the chat; Agent is who it is for, "" everyone
	EntryAnswer = "answer" // a staff member answered in the chat

	SessionChat = "chat"

	ChatDays    = 14  // how far back the chat shows
	MaxChatShow = 200 // the most entries it shows at once
)

// Post writes the person's message in the chat and asks the staff it is for to answer: to, one staff member's ID, or
// "" for all of them who are not paused. It returns who was asked.
func (s *Store) Post(p Project, team []persona.Agent, to, text string) ([]persona.Agent, error) {
	text = strings.TrimSpace(clean(text))
	switch {
	case text == "":
		return nil, errors.New("write something")
	case len([]rune(text)) > MaxMessageRunes:
		return nil, fmt.Errorf("a message is at most %d characters", MaxMessageRunes)
	}
	var asked []persona.Agent
	who := "You to everyone"
	for _, a := range team {
		switch {
		case to != "" && a.ID == to:
			if a.Paused {
				return nil, fmt.Errorf("%s is paused: resume them to chat", a.Name)
			}
			asked, who = []persona.Agent{a}, "You to "+a.Name
		case to == "" && !a.Paused:
			asked = append(asked, a)
		}
	}
	if len(asked) == 0 {
		if to != "" {
			return nil, errors.New("that staff member is not on this project")
		}
		return nil, errors.New("there is nobody on the staff to answer: hire some, or resume one")
	}
	if _, err := s.Log(p.ID, to, who, EntryChat, text); err != nil {
		return nil, err
	}
	for _, a := range asked {
		if err := s.OweChat(p.ID, a.ID); err != nil {
			return asked, err
		}
	}
	return asked, nil
}

// OweChat records that a staff member owes the chat an answer; owing one already changes nothing.
func (s *Store) OweChat(project, agent string) error {
	now := s.now().UnixNano()
	return s.with(func(db *sql.DB) error {
		_, err := db.Exec(`INSERT OR IGNORE INTO project_chat_wait(project, agent, at) VALUES(?, ?, ?)`, project, agent, now)
		return err
	})
}

// ChatWait is a staff member who owes the chat an answer.
type ChatWait struct {
	Project string
	Agent   string
	At      time.Time
}

// ChatWaits are the answers owed, oldest first; project "" is every project's.
func (s *Store) ChatWaits(project string) ([]ChatWait, error) {
	var out []ChatWait
	err := s.with(func(db *sql.DB) error {
		q, args := `SELECT project, agent, at FROM project_chat_wait`, []any{}
		if project != "" {
			q, args = q+` WHERE project = ?`, append(args, project)
		}
		rows, err := db.Query(q+` ORDER BY at`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w ChatWait
			var at int64
			if err := rows.Scan(&w.Project, &w.Agent, &at); err != nil {
				return err
			}
			w.At = time.Unix(0, at)
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, err
}

// TakeChatWait marks an owed answer as started, and says whether it was still owed: each is started once.
func (s *Store) TakeChatWait(project, agent string) (bool, error) {
	var took bool
	err := s.with(func(db *sql.DB) error {
		res, err := db.Exec(`DELETE FROM project_chat_wait WHERE project = ? AND agent = ?`, project, agent)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		took = n == 1
		return nil
	})
	return took, err
}

// Chat is the project's journal for the last ChatDays days, oldest first, at most MaxChatShow entries, and only
// those after the entry with ID after (0 for all).
func (s *Store) Chat(project string, after int64) ([]JournalEntry, error) {
	all, err := s.Journal(project, "", ChatDays)
	if err != nil {
		return nil, err
	}
	out := []JournalEntry{}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].ID > after {
			out = append(out, all[i])
		}
	}
	if len(out) > MaxChatShow {
		out = out[len(out)-MaxChatShow:]
	}
	return out, nil
}

// ChatPrompt asks a staff member to answer the chat. What the person wrote for it, or for everyone, since it last
// answered is the prompt, as the person's own words; the rest of the conversation and today's work were written by
// agents too, so they go with the written part.
func (w Workday) ChatPrompt() (prompt, written string) {
	entries, _ := w.Store.Journal(w.Project.ID, "", 3)
	var asked, convo, work []string
	answered := false // walking newest first: what came after this staff member's last answer is unanswered
	for _, e := range entries {
		switch {
		case e.Kind == EntryAnswer && e.Agent == w.Agent.ID:
			answered = true
			convo = append(convo, fmt.Sprintf("- %s, you: %s", e.At.Format("Mon 15:04"), clip(e.Text, 600)))
		case e.Kind == EntryChat:
			if !answered && (e.Agent == "" || e.Agent == w.Agent.ID) {
				asked = append(asked, fmt.Sprintf("- %s: %s", e.At.Format("Mon 15:04"), e.Text))
			} else {
				convo = append(convo, fmt.Sprintf("- %s, %s: %s", e.At.Format("Mon 15:04"), e.Who, clip(e.Text, 600)))
			}
		case e.Kind == EntryAnswer:
			convo = append(convo, fmt.Sprintf("- %s, %s: %s", e.At.Format("Mon 15:04"), e.Who, clip(e.Text, 600)))
		case e.Day == w.Day && len(work) < 30:
			who := e.Who
			if who == "" {
				who = "the person"
			}
			work = append(work, fmt.Sprintf("- %s, %s (%s): %s", e.At.Format("15:04"), who, e.Kind, clip(e.Text, 300)))
		}
		if len(convo) >= 20 {
			break
		}
	}
	reverse(asked)
	reverse(convo)
	reverse(work)
	var b strings.Builder
	var mine []string
	for _, c := range w.board() {
		if strings.EqualFold(c.Agent, w.Agent.Name) && c.Column != kanban.Done {
			mine = append(mine, "- "+line(c))
		}
	}
	if len(convo) > 0 {
		b.WriteString("The project's chat before this:\n" + strings.Join(convo, "\n") + "\n\n")
	}
	if len(work) > 0 {
		b.WriteString("The project's work today:\n" + strings.Join(work, "\n") + "\n\n")
	}
	if len(mine) > 0 {
		b.WriteString("Your cards on the board that are not done:\n" + strings.Join(mine, "\n") + "\n" +
			"A card in Ready needs nobody's approval: it starts by itself as a task while you are at work (" + w.Project.HoursOf(w.Agent).String() +
			") and the project has room. The board says why one has not started.\n\n")
	}
	written = strings.TrimSpace(b.String())
	if len(asked) == 0 {
		asked = []string{"- (nothing new: they may have been answered already; say briefly where your work stands)"}
	}
	prompt = fmt.Sprintf("The person who runs this project wrote in its chat, to you or to the whole team:\n%s\n\n"+
		"Answer them as %s (%s), in a few short lines, from what you know: your notes, your last report, the board and today's work. "+
		"This is a conversation, not a work session: do not start new work now. If they ask you to do something, add it to your next plan with plan_add and say so; "+
		"if a teammate is better placed, say who. If you do not know, say so rather than guess. Your reply is posted in the chat as it is.",
		strings.Join(asked, "\n"), w.Agent.Name, roleOr(w.Agent.Role))
	return prompt, written
}

func roleOr(role string) string {
	if strings.TrimSpace(role) == "" {
		return "on the project's staff"
	}
	return role
}

func reverse(s []string) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
