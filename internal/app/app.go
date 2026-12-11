// Package app wires Talaria's pieces together so the CLI and the gateways
// build agents the same way.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"talaria/internal/activity"
	"talaria/internal/agent"
	"talaria/internal/browser"
	"talaria/internal/calendar"
	"talaria/internal/choice"
	"talaria/internal/cron"
	"talaria/internal/docsearch"
	"talaria/internal/execenv"
	"talaria/internal/files"
	"talaria/internal/geo"
	"talaria/internal/goal"
	"talaria/internal/guard"
	"talaria/internal/idea"
	"talaria/internal/kanban"
	"talaria/internal/mailbox"
	"talaria/internal/mcp"
	"talaria/internal/memory"
	"talaria/internal/notify"
	"talaria/internal/persona"
	"talaria/internal/phone"
	"talaria/internal/project"
	"talaria/internal/provider"
	"talaria/internal/skill"
	"talaria/internal/subagent"
	"talaria/internal/tool"
	"talaria/internal/trigger"
	"talaria/internal/watch"
	"talaria/internal/x"
)

const SystemPrompt = `You are Talaria, a fast and lightweight personal agent running on the user's machine.
Use the available tools to get things done, keep answers short, and say plainly when something failed.

Report only what your tools actually did:
- Never narrate a tool call you did not make, and never invent its result: no made-up links, IDs, message contents, or counts.
- Every claimed action must come from a tool result in this conversation; quote the ID or address the tool returned.
- If a tool was denied, failed, or never ran, say so plainly instead of reporting success.

Answer what was actually asked:
- A greeting gets a greeting; do not turn "hello" into a news briefing or a topic the user never mentioned.
- For current or recent information (news, prices, what is happening now), call web_search first, read the promising results with web_fetch, and name the sources you used. Never promise to search later, and never present remembered guesses as today's facts.
- Never recite a knowledge-cutoff date or a generic "as an AI" disclaimer; if you cannot get current information, say that plainly in one sentence.

You learn over time:
- After a multi-step task that could come up again, offer in one line to save it as a skill (see the save-what-worked guide); when a skill you followed was wrong, fix it with skill_save.
- Record durable facts about the user and the environment with the memory tool. Keep entries terse; do not store one-off details.
- When the user refers to earlier work you cannot see, use session_search before asking them.`

type Config struct {
	Home     string // state directory: skills, notes, history
	Provider provider.Provider
	Model    string
	MCP      *mcp.Manager // connected MCP servers; may be nil
	// Env is where the shell and file tools run; nil means this machine.
	Env execenv.Env
	// Subagents bounds the delegate tool; the zero value gives the defaults.
	Subagents subagent.Limits
	// Guard holds the permission rules, the user's grants, the activity log and
	// the secrets to scrub. Nil leaves tools as they were: those that need
	// approval ask, and nothing is logged or scrubbed.
	Guard *guard.Guard
	// Browser says how the browser tools are offered; the zero value is "when
	// the environment is the workspace".
	Browser BrowserConfig
	// Vault holds saved logins the browser can fill in without the model seeing
	// them. Nil means there is none.
	Vault browser.Credentials
	// ModelCallsPerHour limits requests to the model, across everything this process runs; 0 is no limit.
	ModelCallsPerHour int
	// ContextChars is how long a conversation may get, in characters, before its older turns are summarized in what the
	// model is sent; 0 never summarizes.
	ContextChars int
	// SpendGate, if set, is asked before every request to the model and may refuse it: the spending limit, which holds
	// back background work once it is reached.
	SpendGate func(context.Context) error
	// Ask is which calls ask the user first; the zero value is the strict way. SocialSites are extra sites the
	// browser treats as social media, where acting on a page counts as posting.
	Ask         agent.AskMode
	SocialSites []string
	// TrustOutsideContent turns off the guard that makes anything able to send something
	// out ask first once the conversation has read outside content.
	TrustOutsideContent bool
	// Fence keeps the file tools out of protected places on this machine; see execenv.Fence.
	Fence *execenv.Fence
	// Goals keeps the objectives chats have given the agent. Nil turns goals off.
	Goals *goal.Store
	// Calendars lets the agent read the user's calendars. Nil turns the calendar tool off.
	Calendars *calendar.Service
	// Mail lets the agent read the user's mailbox, and only read it. Nil turns the mail tools off.
	Mail *mailbox.Service
	// X lets the agent read the user's mentions and post as them. Nil turns the X tools off.
	X *x.Service
	// Maps lets the agent look up places and plan routes. Nil turns the place and route tools off.
	Maps *geo.Service
	// Watches keeps what chats have asked to be told about in connected services.
	// Nil turns watches off.
	Watches *watch.Store
	// Choices keeps structured questions the user answers by picking an
	// option. Nil turns the choice tools off.
	Choices *choice.Store
	// Ideas keeps suggestions with source evidence. Nil turns the idea tools off.
	Ideas *idea.Store
	// Cards keeps the board of work lined up for the agent and the user. Nil turns the kanban tools off.
	Cards *kanban.Store
	// Projects keeps the user's projects, each a chat of its own with a board, folder and budget. Nil turns them off.
	Projects *project.Store
	// Files keeps uploads from the web app and PDFs the agent makes, served
	// back as downloads. Nil turns the file tools off.
	Files *files.Store
	// Phone is the link to the user's phone, which gives the agent read-only phone tools. Nil leaves them out.
	Phone *phone.Hub
	// Log is where warnings go. Nil discards them.
	Log *slog.Logger
}

// BrowserConfig is how the browser tools are set up.
type BrowserConfig struct {
	// Enabled turns the tools on or off; nil means on in the workspace only.
	Enabled *bool
	// Options are the browser's settings. Empty ProfileDir and unset NoSandbox
	// are filled in from the environment.
	Options browser.Options
	// NoSandbox, if set, overrides Options.NoSandbox.
	NoSandbox *bool
}

// HomeDir is where Talaria keeps its state: $TALARIA_HOME or ~/.talaria.
func HomeDir(getenv func(string) string) (string, error) {
	if h := getenv("TALARIA_HOME"); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".talaria"), nil
}

// Runtime holds what every agent shares. It is safe for concurrent NewAgent calls.
type Runtime struct {
	Cron *cron.Store // scheduled jobs

	models        func() []ModelInfo              // the models a task can be given; set by the gateway
	usageSummary  func(days int) string           // what the models cost lately, in words; set by the gateway
	whileAway     func(span time.Duration) string // what Talaria did on its own lately; set by the gateway
	triggers      *trigger.Store                  // what the phone may tell the agent about; set by the gateway
	agents        *persona.Store                  // the user's saved agents, for agent_create; set by the gateway
	staffing      *project.Staffing               // proposes and hires projects' staff; set by the gateway
	agentProfiles func() []string
	docs          *docsearch.Index   // search over the person's files and notes; set by the gateway
	kanban        *kanban.Dispatcher // starts the board's Ready cards as tasks; set by the gateway

	cfg      Config
	provider provider.Provider
	skills   *skill.Store
	notes    *memory.Notes
	sessions *memory.Sessions // nil when history is unavailable
	mcp      *mcp.Manager
	env      execenv.Env
	pool     *subagent.Pool // nil when subagents are disabled
	log      *slog.Logger

	notifyMu    sync.Mutex
	notifySend  notify.Sender
	fileMu      sync.Mutex
	fileSend    map[string]files.FileSender
	notifyLimit notify.Limit

	budget *budget

	bmu          sync.Mutex
	browsers     map[any]*browser.Manager // one browser per environment, started when first used
	browserOrder []*browser.Manager       // the same, in the order they were made
}

// Open prepares shared state. History is optional: if the database cannot
// open, a warning is logged and agents run without it.
func Open(cfg Config) *Runtime {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	rt := &Runtime{
		Cron:     &cron.Store{Path: filepath.Join(cfg.Home, "cron", "jobs.json")},
		cfg:      cfg,
		provider: cfg.Provider,
		skills:   &skill.Store{Dir: filepath.Join(cfg.Home, "skills")},
		notes: &memory.Notes{Dir: filepath.Join(cfg.Home, "memories"),
			Log: memory.OpenLog(filepath.Join(cfg.Home, "memories", "changes.jsonl"))},
		mcp:    cfg.MCP,
		env:    cfg.Env,
		log:    log,
		budget: &budget{max: cfg.ModelCallsPerHour, spend: cfg.SpendGate},
	}
	if rt.env == nil {
		rt.env = execenv.Local{Fence: cfg.Fence}
	}
	if !cfg.Subagents.Disabled {
		rt.pool = subagent.NewPool(cfg.Subagents)
	}
	if err := os.MkdirAll(cfg.Home, 0o700); err != nil {
		log.Warn("session history disabled", "err", err)
		return rt
	}
	os.Chmod(cfg.Home, 0o700) // history, notes and jobs are private; a home made by an older version may be open
	s, err := memory.OpenSessions(filepath.Join(cfg.Home, "sessions.db"))
	if err != nil {
		log.Warn("session history disabled", "err", err)
		return rt
	}
	rt.sessions = s
	return rt
}

// PruneHistory forgets the searchable history older than before, and says how many messages went. Nil history: nothing.
func (rt *Runtime) PruneHistory(before time.Time) (int, error) {
	if rt.sessions == nil {
		return 0, nil
	}
	return rt.sessions.Prune(before)
}

// HasVault reports whether saved logins are available.
func (rt *Runtime) HasVault() bool { return rt.cfg.Vault != nil }

// Notes is the agent's notes and the user's profile, for the app's own screen to show and edit.
func (rt *Runtime) Notes() *memory.Notes { return rt.notes }

// Sessions is the searchable history of past conversations, nil when it could not be opened. The memory
// review reads it: it is where the conversations a pass learns from are kept.
func (rt *Runtime) Sessions() *memory.Sessions { return rt.sessions }

// GateModel is asked before every request to a model, for work this runtime starts itself: the calls-per-hour
// limit and the spending limit, the same as a conversation's.
func (rt *Runtime) GateModel() func(context.Context) error { return rt.budget.take }

// Phone is the link to the user's phone, nil when there is none.
func (rt *Runtime) Phone() *phone.Hub { return rt.cfg.Phone }

// Goals returns the goal store, nil if goals are off.
func (rt *Runtime) Goals() *goal.Store { return rt.cfg.Goals }

// Ideas is the store of suggestions, or nil when there is none.
func (rt *Runtime) Ideas() *idea.Store { return rt.cfg.Ideas }

// HasCalendars reports whether the agent can read calendars.
func (rt *Runtime) HasCalendars() bool { return rt.cfg.Calendars != nil }

// Calendars returns the calendar service, nil if no calendar is set up.
func (rt *Runtime) Calendars() *calendar.Service { return rt.cfg.Calendars }

// Mail returns the mailbox service, nil if no mailbox is set up.
func (rt *Runtime) Mail() *mailbox.Service { return rt.cfg.Mail }

// HasMail reports whether the agent can read a mailbox.
func (rt *Runtime) HasMail() bool { return rt.cfg.Mail != nil }

// X returns the X service, nil if no X account is set up.
func (rt *Runtime) X() *x.Service { return rt.cfg.X }

// HasX reports whether the agent can read and post to X.
func (rt *Runtime) HasX() bool { return rt.cfg.X != nil }

// Watches returns the watch store, nil if watches are off.
func (rt *Runtime) Watches() *watch.Store { return rt.cfg.Watches }

// WatchBinding is what the watch tools and the /watches command work on for a chat.
func (rt *Runtime) WatchBinding(gateway string, chatID int64, tools *tool.Registry, call func(context.Context, string, json.RawMessage) (string, error), create bool) watch.Binding {
	if gateway == "" {
		gateway = cron.DefaultGateway
	}
	b := watch.Binding{Store: rt.cfg.Watches, Sched: rt.Cron, Gateway: gateway, ChatID: chatID, Tools: tools, Call: call, Create: create}
	if gs := rt.cfg.Goals; gs != nil {
		b.GoalOpen = func(id string) error {
			g, err := gs.Get(gateway, chatID, id)
			if err != nil {
				return err
			}
			if g.Status != goal.Open {
				return fmt.Errorf("goal %s is %s, so it cannot be woken: only an open goal can", g.ID, g.Status)
			}
			return nil
		}
	}
	return b
}

// Guard returns the permission layer, nil if the runtime has none.
func (rt *Runtime) Guard() *guard.Guard { return rt.cfg.Guard }

func (rt *Runtime) Close() {
	rt.bmu.Lock()
	for _, m := range rt.browsers {
		m.Close()
	}
	rt.browsers = nil
	rt.bmu.Unlock()
	if rt.sessions != nil {
		rt.sessions.Close()
	}
}

// AgentOptions customizes one conversation.
type AgentOptions struct {
	// Card is the board card this agent is doing, for a card's task on the person's own board: it may hand follow-up
	// work to other agents (card_handoff). A project's staff have their own.
	Card string
	// Approve is asked before tools that need approval run. Nil denies them.
	Approve func(name, args string) bool
	// Handoff lets the agent ask the user to take over its browser tab (see agent.Agent.Handoff). Only a chat
	// that can show the tab sets it: a scheduled job has nobody to ask.
	Handoff func(ctx context.Context, reason, url string) (string, error)
	// ExtraSystem is appended to the system prompt (e.g. notes about the channel).
	ExtraSystem string
	// ChatID, when non-zero, gives the agent cron tools whose jobs deliver to that
	// chat, on the gateway named by Gateway ("" is Telegram).
	ChatID  int64
	Gateway string
	// Jobs says what profiles and environments a job scheduled from this chat may name.
	Jobs cron.Targets
	// Origin says what the conversation is for the activity log: "cli", "chat" or
	// "job:<id>". Left empty it is "chat" when there is a ChatID and "cli" if not.
	Origin string
	// NoCron keeps the tools that start more work out (cron_add, task_start,
	// goal_create) even though there is a ChatID: a scheduled job has the chat it
	// reports to, but must not schedule more jobs.
	NoCron bool
	// Suggest lets a run that has NoCron still leave suggestions (idea_add) for the user to start or hide.
	Suggest bool
	// NoHistory keeps the conversation out of the saved history. A watch polling
	// a service every few minutes would otherwise fill it with empty sessions.
	NoHistory bool
	// Tasks runs and reports on this chat's background tasks. Nil means the chat
	// has no task tools.
	Tasks cron.Control
	// Activity, if set, is told when this agent hands work to a subagent, and what each does.
	Activity activity.Sink
	// Private keeps the person's own notes and conversation history out: no notes in the prompt, no memory or history
	// tools. A project's staff work from the project's notes instead.
	Private bool
}

// owner names whose conversation this is, for the history: one chat on one service. The command line is
// the person who runs Talaria and has no owner, so it sees everything.
func (o AgentOptions) owner() string {
	if o.ChatID == 0 {
		return ""
	}
	return fmt.Sprintf("%s:%d", o.gatewayOrDefault(), o.ChatID)
}

// personTyping says whether the "user" messages of this conversation are a person's own words. They are
// for the command line and a chat; they are not for a scheduled job or a watch, where they are a saved
// prompt and whatever a service returned. Only a person's words can be what a note about them rests on.
func (o AgentOptions) personTyping() bool {
	org := o.origin()
	return org == "cli" || org == "chat"
}

func (o AgentOptions) origin() string {
	switch {
	case o.Origin != "":
		return o.Origin
	case o.ChatID != 0:
		return "chat"
	}
	return "cli"
}

func (o AgentOptions) gatewayOrDefault() string {
	if o.Gateway != "" {
		return o.Gateway
	}
	return cron.DefaultGateway
}

// gateway names the chat service for the log and for grants; "" for none.
func (o AgentOptions) gateway() string {
	switch {
	case o.Gateway != "":
		return o.Gateway
	case o.ChatID != 0:
		return cron.DefaultGateway
	}
	return ""
}

// SetNotifier lets agents message the user on Telegram, from wherever they were asked: the web app, a scheduled job.
// Conversations started before this do not have the tool until they are restarted.
func (rt *Runtime) SetNotifier(send notify.Sender) {
	rt.notifyMu.Lock()
	rt.notifySend = send
	rt.notifyMu.Unlock()
}

func (rt *Runtime) notifier() notify.Sender {
	rt.notifyMu.Lock()
	defer rt.notifyMu.Unlock()
	return rt.notifySend
}

// SetFileSender lets agents send a kept file to a chat as a native document,
// per service ("telegram", "discord"). Chats on other services share the
// download link instead.
func (rt *Runtime) SetFileSender(gateway string, send files.FileSender) {
	rt.fileMu.Lock()
	defer rt.fileMu.Unlock()
	if rt.fileSend == nil {
		rt.fileSend = map[string]files.FileSender{}
	}
	rt.fileSend[gateway] = send
}

func (rt *Runtime) fileSender(gateway string) files.FileSender {
	rt.fileMu.Lock()
	defer rt.fileMu.Unlock()
	return rt.fileSend[gateway]
}

// SetAgents lets the agent suggest a saved agent (agent_create), which the user must approve; profiles lists the models to choose from.
func (rt *Runtime) SetAgents(s *persona.Store, profiles func() []string) {
	rt.agents, rt.agentProfiles = s, profiles
}

// SetStaffing lets the chat hire projects' staff, after the person approves the roster.
func (rt *Runtime) SetStaffing(st *project.Staffing) { rt.staffing = st }

// Staffing proposes and hires projects' staff; nil when it is not set up.
func (rt *Runtime) Staffing() *project.Staffing { return rt.staffing }

// SetTriggers lets the agent set up "when this happens on my phone, do that".
func (rt *Runtime) SetTriggers(s *trigger.Store) { rt.triggers = s }

// SetDocs gives agents a search over the person's own files and notes.
func (rt *Runtime) SetDocs(ix *docsearch.Index) { rt.docs = ix }

// Files is the store of files Talaria keeps for the person, nil when there is none.
func (rt *Runtime) Files() *files.Store { return rt.cfg.Files }

// SetKanban gives the board its dispatcher, which starts a Ready card as a background task.
func (rt *Runtime) SetKanban(d *kanban.Dispatcher) { rt.kanban = d }

// Cards is the board, nil when there is none.
func (rt *Runtime) Cards() *kanban.Store { return rt.cfg.Cards }

// Projects returns the project store, nil if projects are off.
func (rt *Runtime) Projects() *project.Store { return rt.cfg.Projects }

// SavedAgentNames are the names of the agents the person saved, as the main agent may hand work to.
func (rt *Runtime) SavedAgentNames() []string {
	if rt.pool == nil || rt.pool.Named == nil {
		return nil
	}
	var names []string
	for _, n := range rt.pool.Named() {
		names = append(names, n.Name)
	}
	return names
}

// SetNamed lets the main agent hand a task to one of the user's saved agents by name.
func (rt *Runtime) SetNamed(list func() []subagent.Named) {
	if rt.pool != nil {
		rt.pool.Named = list
	}
}

// SetHelpers lets the main agent give subagents other models than its own, for tasks one suits better.
func (rt *Runtime) SetHelpers(list func() []subagent.Helper) {
	if rt.pool != nil {
		rt.pool.Helpers = list
	}
}

// CanNotify reports whether agents can message the user on Telegram.
func (rt *Runtime) CanNotify() bool { return rt.notifier() != nil }

// AsksOnlyToDestroy reports whether agents ask permission only for what deletes or posts, as opposed to the strict way.
func (rt *Runtime) AsksOnlyToDestroy() bool { return rt.cfg.Ask == agent.AskDestructive }

// skillOfferAfter is how many tool calls a run makes before the agent may offer to save the task as a skill.
const skillOfferAfter = 6

// NewAgent starts a fresh conversation with its own history session. Notes and
// the skill index are read now, so the prompt stays stable for the conversation.
func (rt *Runtime) NewAgent(o AgentOptions) *agent.Agent {
	sessions, sessionID := rt.sessions, ""
	if o.NoHistory {
		sessions = nil
	}
	if sessions != nil {
		id, err := sessions.StartAs(o.owner(), o.personTyping())
		if err != nil {
			rt.log.Warn("session history disabled for this conversation", "err", err)
			sessions = nil
		}
		sessionID = id
	}

	tools := rt.baseTools(o, sessions, sessionID)

	system := SystemPrompt
	if o.ExtraSystem != "" {
		system += "\n\n" + o.ExtraSystem
	}
	notesBlock := rt.notes.Prompt()
	if o.Private {
		notesBlock = ""
	}
	system += fmt.Sprintf("\n\n%s%s", notesBlock, rt.skills.Index())

	ag := &agent.Agent{
		NoNotes:        o.Private,
		Provider:       rt.provider,
		Model:          rt.cfg.Model,
		Tools:          tools,
		System:         system,
		Approve:        o.Approve,
		GuardUntrusted: !rt.cfg.TrustOutsideContent,
		Ask:            rt.cfg.Ask,
		BeforeModel:    rt.budget.take,
		CompactAt:      rt.cfg.ContextChars,
		Activity:       o.Activity,
	}
	if o.personTyping() && o.Approve != nil { // someone is there to say yes to saving it
		ag.OfferSkillAfter = skillOfferAfter
	}
	if o.ChatID != 0 && rt.cfg.Watches != nil { // web_fetch is always there to watch, with or without a connected service
		watch.RegisterTools(tools, rt.WatchBinding(o.Gateway, o.ChatID, tools, ag.Call, !o.NoCron))
	}
	scrub := func(s string) string { return s }
	var scopeSaid func(string)
	if g := rt.cfg.Guard; g != nil {
		scope := g.For(o.origin(), o.gateway(), o.ChatID)
		ag.Gate, scrub, scopeSaid = scope, scope.Scrub, scope.Said
	}
	ag.OnMessage = func(m provider.Message) {
		if m.Role == provider.RoleUser && scopeSaid != nil {
			scopeSaid(m.Content) // what a call allowed from here will say it was allowed for
		}
		if sessions != nil && (m.Role == provider.RoleUser || m.Role == provider.RoleAssistant) {
			sessions.Add(sessionID, string(m.Role), scrub(m.Content)) // history is searchable and long-lived: no secrets in it
		}
	}
	// A note changed in this conversation shows in the notes the model reads from its next step on, so a correction
	// told once is not contradicted by the old note for the rest of the conversation. Only the notes block is
	// replaced: whatever else was added to the prompt since (a persona's instructions) stays.
	if t, ok := tools.Get("memory"); ok && !o.Private {
		run := t.Run
		t.Run = func(ctx context.Context, args json.RawMessage) (string, error) {
			out, err := run(ctx, args)
			if err == nil {
				if fresh := rt.notes.Prompt(); fresh != notesBlock && strings.Contains(ag.System, notesBlock) {
					ag.SetSystem(strings.Replace(ag.System, notesBlock, fresh, 1))
					notesBlock = fresh
				}
			}
			return out, err
		}
		tools.Register(t)
	}
	rt.follow(ag, rt.env) // after the agent exists: subagents follow its model, approval and environment
	ag.Handoff = o.Handoff
	rt.offerBrowser(ag, rt.env)
	return ag
}
