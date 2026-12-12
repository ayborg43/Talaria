package guard

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"talaria/internal/tool"
)

// DefaultNoRemember lists the tools the "always allow" button is not offered
// for unless the config says otherwise. A shell command can do anything, so
// approving one is not approving the next. The rest are the ones whose effects
// outlast the conversation or run with nobody watching: a file written (a
// startup script, a setting) acts later, and a saved skill, scheduled job, task,
// goal or watch steers the agent when no one is there to approve what it does.
var DefaultNoRemember = []string{"shell", "write_file", "skill_save", "cron_add", "task_start", "kanban_add", "kanban_move", "git_pr", "goal_create", "watch_create", "watch_update", "goal_update", "agent_create", "project_create", "project_staff", "x_post", "social_post", "phone_do", "phone_run"}

// DefaultSessionRemember lists the tools one approval covers for the rest of
// the conversation, unless the config says otherwise. These are the tools an
// agent uses constantly while working; asking about every call would bury the
// approvals that matter. A new conversation asks again, scheduled jobs never
// get it, and a tool with a rule keeps obeying the rule.
var DefaultSessionRemember = []string{"shell", "write_file"}

type rule struct {
	pattern string // as written: a tool name, or a name ending in *
	prefix  bool
	action  tool.Action
}

// knownTools names every tool Talaria itself registers, so a misspelt rule is
// an error at load rather than a rule that silently does nothing. A connected
// service's tools are mcp_<server>_<tool> and cannot be listed here: their
// servers are only known once Talaria runs. TestKnownToolsMatchesTheRegisteredTools
// keeps this list in step with the registrations.
var knownTools = map[string]bool{
	"phone_info": true, "phone_read": true, "phone_do": true, "phone_run": true, "while_away": true, "usage_summary": true, "model_list": true, "docs_search": true, "phone_trigger_add": true, "phone_trigger_list": true, "phone_trigger_remove": true, "docs_read": true,
	"agent_create": true, "browser_back": true, "browser_click": true, "browser_close": true,
	"choice_present": true, "choice_select": true,
	"browser_fill": true, "browser_handoff": true, "browser_open": true, "browser_press": true,
	"browser_screenshot": true, "browser_scroll": true, "browser_select": true,
	"browser_snapshot": true, "browser_type": true, "browser_wait": true,
	"calendar_add": true, "calendar_delete": true, "calendar_events": true, "calendar_update": true,
	"cron_add": true, "cron_list": true, "cron_remove": true,
	"current_time": true, "delegate": true,
	"email_attachment": true, "email_draft": true, "email_folders": true, "email_thread": true, "email_triage": true, "email_list": true, "email_read": true, "email_reply": true, "email_send": true,
	"files_delete": true, "files_list": true, "files_make_pdf": true,
	"files_make_dashboard": true, "files_make_doc": true, "files_make_page": true, "files_make_slides": true, "files_read": true, "files_view": true,
	"files_send": true, "pdf_form_fill": true, "pdf_form_inspect": true,
	"finance_import": true,
	"git_clone":      true, "git_status": true, "git_diff": true, "git_write": true, "git_commit": true, "git_pr": true, "git_signin": true,
	"geo_lookup": true, "geo_reverse": true, "geo_route": true, "geo_places": true,
	"goal_create": true, "goal_get": true, "goal_list": true, "goal_update": true,
	"idea_accept": true, "idea_add": true, "idea_dismiss": true, "idea_edit": true, "idea_list": true,
	"kanban_add": true, "kanban_list": true, "kanban_move": true, "kanban_remove": true,
	"project_list": true, "project_create": true, "project_team": true, "project_staff": true, "project_requests": true, "project_request_answer": true, "project_update": true, "plan_set": true, "plan_add": true, "report_write": true, "note_mine": true, "note_project": true, "card_handoff": true,
	"list_dir": true, "memory": true, "read_file": true, "routine_suggest_fix": true, "session_search": true,
	"shell":        true,
	"skill_delete": true, "skill_list": true, "skill_save": true, "skill_view": true,
	"telegram_notify": true,
	"task_cancel":     true, "task_list": true, "task_start": true,
	"vault_list":   true,
	"watch_create": true, "watch_list": true, "watch_update": true,
	"web_fetch": true, "web_search": true,
	"write_file": true,
	"x_mentions": true, "x_post": true, "social_post": true,
}

// Policy is the configured permission rules.
type Policy struct {
	rules []rule

	session []rule

	mu         sync.RWMutex
	noRemember map[string]bool
}

// ParsePolicy reads rules from the config: each key is a tool name, or a name
// ending in * for a family of tools (such as an MCP server's), and each value
// is "allow", "ask" or "deny". noRemember names tools that "always allow" is
// not offered for; nil means DefaultNoRemember.
func ParsePolicy(rules map[string]string, noRemember []string) (*Policy, error) {
	p := &Policy{noRemember: map[string]bool{}}
	if noRemember == nil {
		noRemember = DefaultNoRemember
	}
	for _, t := range noRemember {
		p.noRemember[t] = true
	}
	parsed, err := parseRules(rules)
	if err != nil {
		return nil, err
	}
	p.rules = parsed
	return p, nil
}

// parseRules reads rules as written in the config: each key a tool name (or a family ending in *) and each value
// allow, ask, handoff or deny.
func parseRules(rules map[string]string) ([]rule, error) {
	var out []rule
	names := make([]string, 0, len(rules))
	for name := range rules {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		verdict := rules[name]
		r := rule{pattern: name}
		switch strings.ToLower(strings.TrimSpace(verdict)) {
		case "allow":
			r.action = tool.Allow
		case "ask":
			r.action = tool.Ask
		case "deny":
			r.action = tool.Deny
		case "handoff":
			r.action = tool.Handoff
		default:
			return nil, fmt.Errorf("rule %q: %q is not allow, ask, handoff or deny", name, verdict)
		}
		switch stars := strings.Count(name, "*"); {
		case name == "" || strings.TrimSpace(name) != name:
			return nil, fmt.Errorf("rule %q: not a tool name", name)
		case stars == 1 && strings.HasSuffix(name, "*"):
			r.prefix, r.pattern = true, strings.TrimSuffix(name, "*")
		case stars > 0:
			return nil, fmt.Errorf("rule %q: * is only allowed at the end of a name", name)
		}
		if err := checkRuleName(name, r.prefix); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// SetRules replaces the rules while Talaria runs, so a change made in Settings applies to the next call at once.
// Nothing changes if any rule is wrong.
func (p *Policy) SetRules(rules map[string]string) error {
	parsed, err := parseRules(rules)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.rules = parsed
	p.mu.Unlock()
	return nil
}

// Rules is the rules in force, as the config writes them.
func (p *Policy) Rules() map[string]string {
	out := map[string]string{}
	if p == nil {
		return out
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, r := range p.rules {
		name := r.pattern
		if r.prefix {
			name += "*"
		}
		out[name] = actionName(r.action)
	}
	return out
}

// checkRuleName rejects a rule for a tool that does not exist, so a typo can
// never silently protect nothing. A name starting with mcp_ is a connected
// service's tool, whose servers are only known once Talaria runs, and a lone *
// covers everything on purpose; both are accepted. A family is accepted when
// it matches at least one tool Talaria has.
func checkRuleName(name string, prefix bool) error {
	if !prefix {
		if knownTools[name] || strings.HasPrefix(name, "mcp_") {
			return nil
		}
		return fmt.Errorf("rule %q: no such tool", name)
	}
	bare := strings.TrimSuffix(name, "*")
	if bare == "" || bare == "mcp" || strings.HasPrefix(bare, "mcp_") {
		return nil
	}
	for tool := range knownTools {
		if strings.HasPrefix(tool, bare) {
			return nil
		}
	}
	return fmt.Errorf("rule %q: no tool starts with %q", name, bare)
}

// SetSession names the tools one approval covers for the rest of the
// conversation: exact tool names, or families ending in * as in the rules.
// Like a rule, a misspelt name is an error rather than a name that matches
// nothing.
func (p *Policy) SetSession(names []string) error {
	var session []rule
	for _, name := range names {
		r := rule{pattern: name}
		switch stars := strings.Count(name, "*"); {
		case name == "" || strings.TrimSpace(name) != name:
			return fmt.Errorf("session name %q: not a tool name", name)
		case stars == 1 && strings.HasSuffix(name, "*"):
			r.prefix, r.pattern = true, strings.TrimSuffix(name, "*")
		case stars > 0:
			return fmt.Errorf("session name %q: * is only allowed at the end of a name", name)
		}
		if err := checkRuleName(name, r.prefix); err != nil {
			return err
		}
		session = append(session, r)
	}
	p.session = session
	return nil
}

// sessionRemembered reports whether one approval covers tool for the rest of
// the conversation. Nil means nothing was configured, which keeps the old
// behaviour of asking every time.
func (p *Policy) sessionRemembered(tool string) bool {
	if p == nil {
		return false
	}
	for _, r := range p.session {
		if !r.prefix && r.pattern == tool {
			return true
		}
		if r.prefix && strings.HasPrefix(tool, r.pattern) {
			return true
		}
	}
	return false
}

// match finds the rule for a tool: an exact name wins, then the longest prefix.
func (p *Policy) match(tool string) (rule, bool) {
	if p == nil {
		return rule{}, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	best, found := rule{}, false
	for _, r := range p.rules {
		switch {
		case !r.prefix && r.pattern == tool:
			return r, true
		case r.prefix && strings.HasPrefix(tool, r.pattern) && (!found || len(r.pattern) > len(best.pattern)):
			best, found = r, true
		}
	}
	return best, found
}

// Rememberable reports whether a choice to always allow tool may be offered
// and kept: not for tools a rule already decides, and not for the ones the
// config keeps out of it, or that were added with NeverRemember.
func (p *Policy) Rememberable(tool string) bool {
	if p == nil {
		return true
	}
	_, decided := p.match(tool)
	p.mu.RLock()
	defer p.mu.RUnlock()
	return !decided && !p.noRemember[tool]
}

// NeverRemember keeps tools out of "always allow", as the config's
// no_remember does, for tools only known once Talaria is running: a
// connected service's tools that send or delete.
func (p *Policy) NeverRemember(tools ...string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, t := range tools {
		p.noRemember[t] = true
	}
}

// Describe lists the rules, one per line.
func (p *Policy) Describe() string {
	if p == nil {
		return "no rules"
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.rules) == 0 {
		return "no rules"
	}
	var b strings.Builder
	for _, r := range p.rules {
		name := r.pattern
		if r.prefix {
			name += "*"
		}
		fmt.Fprintf(&b, "%s: %s\n", name, actionName(r.action))
	}
	return strings.TrimRight(b.String(), "\n")
}

func actionName(a tool.Action) string {
	return [...]string{"allow", "ask", "deny", "handoff"}[a]
}
