package main

import (
	"fmt"
	"strings"

	"talaria/internal/persona"
	"talaria/internal/project"
)

// mentionStaff passes "@Kai …" from any chat to that staff member, in its project's chat, and has the answer sent
// back to that chat. It is not the agent's to answer: ok is false when no staff member has that name, or when one of
// the person's own saved agents has it (which "@name" has always meant, without a project after a slash), and then
// the message is the agent's as written.
func mentionStaff(projects *project.Store, agents *persona.Store, gateway string, chatID int64, text string, kick func()) (string, bool) {
	if projects == nil || agents == nil {
		return "", false
	}
	m, ok := project.ParseMention(text)
	if !ok {
		return "", false
	}
	if m.Project == "" {
		for _, a := range agents.List() {
			if strings.EqualFold(a.Name, m.Name) {
				return "", false
			}
		}
	}
	list, err := projects.List()
	if err != nil {
		return "", false
	}
	found := project.Resolve(m, list, agents.Team)
	switch {
	case len(found) == 0:
		if m.Project != "" { // the slash says it was meant for staff
			return fmt.Sprintf("No project called %q has a staff member called %s.", m.Project, m.Name), true
		}
		return "", false
	case len(found) > 1:
		return project.Ambiguous(m.Name, found), true
	}
	p, a := found[0].Project, found[0].Agent
	if _, err := projects.Post(p, agents.Team(p.ID), a.ID, m.Text); err != nil {
		return fmt.Sprintf("It did not reach %s: %v", a.Name, err), true
	}
	if err := projects.AnswerTo(p.ID, a.ID, project.Origin{Gateway: gateway, ChatID: chatID}); err != nil {
		return fmt.Sprintf("Sent to %s in %s, but its answer will only be in the project's chat: %v", a.Name, p.Name, err), true
	}
	if kick != nil {
		kick()
	}
	reply := fmt.Sprintf("Sent to %s (%s). The answer will come here, and stays in the project's chat.", a.Name, p.Name)
	switch {
	case p.Status != project.Active:
		reply += fmt.Sprintf(" The project is %s, so %s answers once it is active again.", p.Status, a.Name)
	}
	return reply, true
}
