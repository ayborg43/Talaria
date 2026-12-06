package guard

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"talaria/internal/tool"
)

// Guard ties the permission rules, the user's grants, the activity log and
// the redactor together. Any part may be nil: a nil Policy has no rules, nil
// Grants grants nothing, a nil Audit keeps no log, a nil Redact scrubs nothing.
type Guard struct {
	Policy *Policy
	Grants *Grants
	Audit  *Log
	Redact *Redactor
}

// Scope is a Guard as one agent sees it: it knows who the agent is working for,
// so it can find that chat's grants and label the log.
type Scope struct {
	g         *Guard
	origin    string
	gateway   string
	chat      int64
	useGrants bool

	sessionMu sync.Mutex
	session   map[string]bool // tools allowed for this conversation after one approval

	saidMu sync.Mutex
	said   string // the latest message that started the work: what the person asked, or a job's saved prompt
}

// For makes the tool.Gate for one conversation.
//
//	origin   "cli", "chat" or "job:<id>", for the log
//	gateway  the chat service, "" for the command line
//	chat     the chat on it; 0 for none
//
// A chat or the command line may have grants. A scheduled job never does: it
// runs unattended, so only the config's rules apply to it.
func (g *Guard) For(origin, gateway string, chat int64) *Scope {
	return &Scope{g: g, origin: origin, gateway: gateway, chat: chat, useGrants: origin == "cli" || origin == "chat"}
}

func grantKey(gateway string, chat int64) string {
	if gateway == "" {
		return "cli"
	}
	return fmt.Sprintf("%s:%d", gateway, chat)
}

// Verdict implements tool.Gate. A permission rule decides first. Failing that,
// a grant allows, then a session allow; failing that, the tool's own default
// applies.
func (s *Scope) Verdict(name string, needsApproval bool) tool.Verdict {
	if r, ok := s.g.Policy.match(name); ok {
		rule := r.pattern
		if r.prefix {
			rule += "*"
		}
		return tool.Verdict{Action: r.action, Via: "rule", Rule: rule + " = " + actionName(r.action)}
	}
	// A grant is only honoured for a tool it could have been made for: a file edited by hand,
	// or a tool listed in no_remember after the grant was given, does not get round that list.
	if needsApproval && s.useGrants && s.g.Grants != nil && s.g.Policy.Rememberable(name) && s.g.Grants.Allowed(grantKey(s.gateway, s.chat), name) {
		return tool.Verdict{Action: tool.Allow, Via: "grant"}
	}
	if needsApproval && s.useGrants && s.sessionHas(name) {
		return tool.Verdict{Action: tool.Allow, Via: "session"}
	}
	if needsApproval {
		return tool.Verdict{Action: tool.Ask, Via: "auto"}
	}
	return tool.Verdict{Action: tool.Allow, Via: "auto"}
}

// RememberSession allows tool for the rest of this conversation, after the
// user approved one call. It only sticks for tools the policy names for it,
// and never for scheduled jobs; anything else is silently ignored, so callers
// need not check first.
func (s *Scope) RememberSession(tool string) {
	if !s.useGrants || !s.g.Policy.sessionRemembered(tool) {
		return
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.session == nil {
		s.session = map[string]bool{}
	}
	s.session[tool] = true
}

func (s *Scope) sessionHas(tool string) bool {
	if !s.g.Policy.sessionRemembered(tool) {
		return false
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	return s.session[tool]
}

// maxBecause is how much of what the person asked is kept beside a call that ran because of it.
const maxBecause = 160

// Said tells the scope the message that started the work (a person's message, or a job's saved prompt), so a
// call it allows can say what it was allowed for. A watch's message is whatever a service returned, which is
// not anyone's request, so it is never kept.
func (s *Scope) Said(text string) {
	if strings.HasPrefix(s.origin, "watch:") {
		return
	}
	s.saidMu.Lock()
	s.said = text
	s.saidMu.Unlock()
}

// because says in words what allowed a call that ran. A plain read is not explained: it needs no one's leave.
func (s *Scope) because(e tool.Entry) string {
	if !e.Allowed {
		return ""
	}
	switch e.Via {
	case "rule":
		return "your rule " + e.Rule
	case "grant":
		return "you chose to always allow " + e.Tool + " in this chat"
	case "session":
		return "you allowed " + e.Tool + " earlier in this conversation"
	case "prompt", "approved":
		return "you approved it"
	case "outside content":
		return "you approved it, after it had read content from outside"
	}
	if !e.Acts {
		return ""
	}
	s.saidMu.Lock()
	said := oneLine(s.said, maxBecause)
	s.saidMu.Unlock()
	switch {
	case strings.HasPrefix(s.origin, "watch:"):
		return "a watch you set up (" + s.origin + ")"
	case strings.HasPrefix(s.origin, "job:") && said != "":
		return "your scheduled job (" + s.origin + ") asked: “" + said + "”"
	case strings.HasPrefix(s.origin, "job:"):
		return "your scheduled job (" + s.origin + ")"
	case said != "":
		return "you asked: “" + said + "”"
	}
	return ""
}

// Scrub implements tool.Gate.
func (s *Scope) Scrub(text string) string { return s.g.Redact.Scrub(text) }

// Record implements tool.Gate.
func (s *Scope) Record(e tool.Entry) {
	if s.g.Audit == nil {
		return
	}
	r := Record{
		Time: time.Now().UTC(), Origin: s.origin, Gateway: s.gateway, Chat: s.chat,
		Tool: e.Tool, Label: e.Label, Allowed: e.Allowed, Via: e.Via, Rule: e.Rule, Status: e.Status,
		Args:    clip(s.g.Redact.Scrub(e.Args), maxArgsShown),
		Result:  clip(s.g.Redact.Scrub(e.Result), maxResultKept),
		Because: s.g.Redact.Scrub(s.because(e)), // the words are the person's own, and may hold a secret they pasted
		Bytes:   len(e.Result), Millis: e.Took.Milliseconds(),
	}
	s.g.Audit.Append(r) // a log that cannot be written must not stop the agent
}

// Rememberable reports whether this scope may keep a choice to always allow tool.
func (s *Scope) Rememberable(tool string) bool {
	return s.useGrants && s.g.Grants != nil && s.g.Policy.Rememberable(tool)
}

// Remember records that this scope's chat always allows a tool. It is what the
// "always allow" button does.
func (s *Scope) Remember(tool string) error {
	if s.g.Grants == nil {
		return fmt.Errorf("remembering is not set up")
	}
	return s.g.Grants.Add(grantKey(s.gateway, s.chat), tool)
}

// ChatPermissions is the Guard as a chat service's engine uses it: one
// service, many chats.
type ChatPermissions struct {
	G       *Guard
	Gateway string
}

// Rememberable reports whether "always allow" is offered for a tool.
func (p ChatPermissions) Rememberable(tool string) bool {
	return p.G.Grants != nil && p.G.Policy.Rememberable(tool)
}

// Remember keeps a chat's choice to always allow a tool.
func (p ChatPermissions) Remember(chat int64, tool string) error {
	if p.G.Grants == nil {
		return fmt.Errorf("remembering is not set up")
	}
	return p.G.Grants.Add(grantKey(p.Gateway, chat), tool)
}

// Describe says what a chat may do without asking.
func (p ChatPermissions) Describe(chat int64) string {
	var b strings.Builder
	b.WriteString("Rules from the config file:\n" + p.G.Policy.Describe())
	b.WriteString("\n\nTools this chat always allows: ")
	var granted []string
	if p.G.Grants != nil {
		granted = p.G.Grants.List(grantKey(p.Gateway, chat))
	}
	if len(granted) == 0 {
		b.WriteString("none")
	} else {
		b.WriteString(strings.Join(granted, ", "))
	}
	return b.String()
}

// Reset forgets a chat's grants and says how many there were.
func (p ChatPermissions) Reset(chat int64) (int, error) {
	if p.G.Grants == nil {
		return 0, nil
	}
	return p.G.Grants.Reset(grantKey(p.Gateway, chat))
}

// Activity renders a chat's most recent tool calls for display in the chat.
func (p ChatPermissions) Activity(chat int64, n int) string {
	if p.G.Audit == nil {
		return "The activity log is turned off."
	}
	recs, err := p.G.Audit.Recent(Filter{Gateway: p.Gateway, Chat: chat}, n)
	if err != nil {
		return "Could not read the activity log: " + err.Error()
	}
	if len(recs) == 0 {
		return "Nothing has been run in this chat yet."
	}
	lines := make([]string, len(recs))
	for i, r := range recs {
		lines[i] = Format(r)
	}
	return strings.Join(lines, "\n")
}
