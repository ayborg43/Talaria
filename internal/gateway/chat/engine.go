package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"talaria/internal/agent"
	"talaria/internal/metrics"
	"talaria/internal/provider"
	"talaria/internal/routing"
	"talaria/internal/tool"
)

const (
	queueDepth      = 8
	approvalArgsMax = 900
	// approvalArgsHard is the most that is put to a person to approve at all.
	approvalArgsHard = 12000
)

// Engine connects the private chats of one chat service to agents.
//
// Only allowlisted users are served. With an empty allowlist it runs in setup
// mode: it never starts an agent and only tells people their user ID so it can
// be added.
type Engine struct {
	T       Transport
	Allowed map[int64]bool
	// NewAgent builds a fresh conversation for a chat. approve must be installed
	// as the agent's Approve func so risky tools prompt through the chat.
	NewAgent func(chatID int64, approve func(name, args string) bool) *agent.Agent
	Logf     func(format string, args ...any)

	ApprovalTimeout time.Duration // default 5m

	// Permissions, if set, adds an Always button to approval prompts, and the
	// permissions and log commands.
	Permissions Permissions

	// Commands are further commands this service's users may type, such as
	// /tasks and /goals, keyed by name without the prefix.
	Commands map[string]Command
	// OnUserMessage, if set, is told when a user sends a message for the agent
	// (not a command): the user is there, and has a say in anything under way.
	OnUserMessage func(chatID int64)
	// Mention, if set, is offered each message that starts with "@": one for someone other than the agent (a project's
	// staff member) is passed on there, and what it answers is sent here at once instead of asking the agent. ok false
	// leaves the message to the agent.
	Mention func(chatID int64, text string) (reply string, ok bool)
	// StopBackground, if set, stops the chat's background tasks and says how many.
	// /stop uses it when nothing is running in the conversation itself.
	StopBackground func(chatID int64) int

	// Stream shows replies as they are written, by editing one message in place.
	Stream       bool
	EditInterval time.Duration // overrides the transport's own interval when set

	// Environment, if set, says where the shell and file tools run; it is shown in /help.
	Environment string

	// Environments, if set, lets each chat choose where its shell and file tools
	// run with /env, among the ones the operator allows.
	Environments *Environments

	// Backends, if set, lets each chat choose its model profile with /model;
	// Prefs, if also set, remembers the choices across restarts.
	Backends *Backends
	Prefs    ChatPrefs

	// RouterSettings, if set, is asked at each message for the smart-routing choices (see RouterSettings). Learn, if
	// set, is what has been learned about how replies were received; the router consults it when Learn is on.
	RouterSettings func() RouterSettings
	Learn          *routing.Store
	// Agents lists the saved agents a message can be handed to by starting with @name. Nil turns that off.
	Agents func() []Persona

	// MessagesPerMinute limits how fast one chat may give the agent work, a burst of that many
	// included; 0 is no limit. Commands such as /stop are never limited.
	MessagesPerMinute int

	// Outbox, if set, keeps messages that could not be delivered, on disk, and
	// retries them in the background. Nil drops them after logging, as before.
	Outbox *Outbox

	// HeldPath, if set, makes a request for permission wait for the user's answer instead of holding the work up:
	// the request is kept in this file, the agent carries on with what it can, and when the user answers, even
	// after a restart, the call is run (or dropped) and the work is taken up again. Held may be given instead,
	// ready made.
	HeldPath string
	Held     *HeldStore
	// Destructive says only deleting and posting ask, so a yes covers that one call and no more: "always allow"
	// is not offered, and one approval does not cover the rest of the conversation.
	Destructive bool

	classMu    sync.Mutex
	classCache map[string]routing.Kind

	lim     limiter
	root    context.Context
	workers sync.WaitGroup
	mu      sync.Mutex
	chats   map[int64]*chat
	pending map[string]*pendingApproval
	// answered remembers the held requests answered during this run, so a second press says so.
	answered map[string]bool
	nextID   int
}

type chat struct {
	id     int64
	queue  chan string
	resume chan resumeJob // answered requests, to carry out and carry on from
	task   string         // what the user last asked for, kept with a request that has to wait

	mu       sync.Mutex
	agent    *agent.Agent       // nil: build a fresh one on the next message
	pending  []provider.Message // a stored conversation to take up when the next agent is built
	cancel   context.CancelFunc
	runCtx   context.Context
	ended    chan struct{} // closed when the task running now has finished unwinding; nil when none runs
	profile  string        // model profile chosen with /model; "" is the default
	once     string        // a profile for the next task only: a retry on a stronger model
	onceKind routing.Kind  // what the reply it replaces was taken for
	lastKind string        // what the router took the latest message for, to say where its cost went
	// persona is the named agent this chat is talking with now, or nil; baseSystem is the system prompt the agent was
	// built with, to which the persona's is added.
	persona    *Persona
	baseSystem string
	live       *liveReply // the reply being streamed, while a task runs

	envName      string             // environment chosen with /env; "" is the default
	applied      string             // the environment this chat's agent is using now
	turns        int                // tasks the current agent has run
	switching    chan struct{}      // closed when the /env switch in progress finishes; nil if none
	switchCancel context.CancelFunc // stops waiting for that switch
	switchGen    int                // which /env request is the latest
}

// Command is a command the engine does not know itself.
type Command struct {
	Help string // one line for /help, such as "shows what runs in the background"
	Run  func(chatID int64, args []string) string
}

// HasCommand reports whether name (without the prefix) is one of the engine's
// own commands or one added with Commands.
func (e *Engine) HasCommand(name string) bool {
	switch name {
	case "start", "help", "whoami", "new", "stop", "model", "env", "log", "permissions":
		return true
	}
	_, ok := e.Commands[name]
	return ok
}

// resumeJob is a held request the user has answered.
type resumeJob struct {
	h      Held
	choice Choice
}

type pendingApproval struct {
	chatID int64
	tool   string
	ch     chan Choice
}

// Permissions is what the engine needs to let users keep a decision, see what
// they have decided, and see what the agent has done.
type Permissions interface {
	// Rememberable reports whether "always allow" is offered for a tool.
	Rememberable(tool string) bool
	// Remember keeps a chat's choice to always allow a tool.
	Remember(chat int64, tool string) error
	// Describe says what the rules are and what this chat has always allowed.
	Describe(chat int64) string
	// Reset forgets the chat's choices and says how many there were.
	Reset(chat int64) (int, error)
	// Activity renders the chat's last n tool calls.
	Activity(chat int64, n int) string
}

func (e *Engine) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

// Start prepares the engine to serve. Everything the engine does ends when ctx does.
func (e *Engine) Start(ctx context.Context) {
	e.mu.Lock() // other goroutines (a job asking for a chat's Selection) may already be calling in
	e.root = ctx
	e.chats = map[int64]*chat{}
	e.pending = map[string]*pendingApproval{}
	e.answered = map[string]bool{}
	if e.Held == nil && e.HeldPath != "" {
		e.Held = &HeldStore{Path: e.HeldPath}
	}
	e.mu.Unlock()
	if e.ApprovalTimeout == 0 {
		e.ApprovalTimeout = 5 * time.Minute
	}
	if e.Outbox != nil {
		go e.drainLoop(ctx)
	}
	if e.Held != nil {
		e.recoverHeld()
	}
}

// drainLoop retries queued messages: once right away, for the backlog from
// while the gateway was away, then every few minutes. It ends with ctx.
func (e *Engine) drainLoop(ctx context.Context) {
	e.drainOutbox(ctx)
	t := time.NewTicker(outboxDrainInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.drainOutbox(ctx)
		}
	}
}

// drainOutbox attempts the oldest queued messages, oldest first. One that goes
// through is forgotten; one tried too often is dropped with a log line.
func (e *Engine) drainOutbox(ctx context.Context) {
	for i := 0; i < maxOutboxDrain; i++ {
		entry, ok, err := e.Outbox.Claim()
		if err != nil {
			e.logf("%s: the outbox is unreadable, will try again: %v", strings.ToLower(e.T.Service()), err)
			return
		}
		if !ok {
			return
		}
		if entry.Attempts > maxOutboxAttempts {
			e.Outbox.Done(entry.ID)
			e.logf("%s: dropping a queued message after %d tries", strings.ToLower(e.T.Service()), entry.Attempts-1)
			continue
		}
		if err := sendWithRetry(ctx, e.T, entry.Chat, entry.Text); err != nil {
			continue // the recorded attempt stands; the next pass tries again
		}
		e.Outbox.Done(entry.ID)
	}
}

// Wait blocks, for at most timeout, until every chat's worker has finished its
// task. Call it after the context given to Start has ended, so that a task cut
// short has recorded how it ended before the process exits.
func (e *Engine) Wait(timeout time.Duration) {
	done := make(chan struct{})
	go func() { e.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// Incoming handles one message from a user in their private chat. It must not
// block: agent work happens on per-chat workers.
func (e *Engine) Incoming(chatID, userID int64, text string) {
	if text == "" {
		return
	}
	cmd := command(text)
	args := strings.Fields(text)
	if len(args) > 0 {
		args = args[1:]
	}

	if !e.Allowed[userID] {
		// Anyone on the internet can write to a bot. Answering each takes a request to the chat
		// service, and answering a flood of them gets the bot rate limited, or banned.
		if (cmd == "/start" || cmd == "/whoami") && e.lim.allowStrangerReply(userID) {
			e.send(chatID, fmt.Sprintf("Not authorized. Your %s user ID is %s. "+
				"The owner can add it to %s.", e.T.Service(), e.userLabel(userID), allowlistVar(e.T.Service())))
		}
		return
	}

	c := e.chatFor(chatID)
	switch cmd {
	case "/start", "/help":
		help := "Talaria is ready. Send a message to chat.\n" + e.cmd("new") + " starts a fresh conversation (reloads notes and skills).\n" + e.cmd("stop") + " cancels the current task."
		if e.Backends != nil && len(e.Backends.Names) > 0 {
			help += "\n" + e.cmd("model") + " shows or changes the model for this chat."
		}
		if e.Permissions != nil {
			help += "\n" + e.cmd("log") + " shows what the agent has run here, and " + e.cmd("permissions") + " what it may run without asking."
		}
		names := make([]string, 0, len(e.Commands))
		for name := range e.Commands {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			help += "\n" + e.cmd(name) + " " + e.Commands[name].Help + "."
		}
		switch {
		case e.canSwitch():
			help += "\n" + e.cmd("env") + " shows or changes where this chat's shell and file tools run."
		case e.Environment != "":
			help += "\nShell and file tools run in " + e.Environment + "."
		}
		e.send(c.id, help)
	case "/log":
		if e.Permissions == nil {
			e.send(c.id, "The activity log is not set up.")
			break
		}
		e.send(c.id, e.Permissions.Activity(c.id, 10))
	case "/permissions":
		e.handlePermissions(c, args)
	case "/model":
		e.handleModel(c, args)
	case "/env":
		e.handleEnv(c, args)
	case "/whoami":
		e.send(c.id, fmt.Sprintf("Your %s user ID is %s.", e.T.Service(), e.userLabel(userID)))
	case "/new":
		c.stop()
		c.mu.Lock()
		c.agent = nil
		c.mu.Unlock()
		e.send(c.id, "Started a new conversation.")
	case "/stop":
		switch ranTask, waiting := c.stop(), c.cancelSwitch(); {
		case ranTask:
			e.send(c.id, "Stopped.")
		case waiting: // stopping a switch reports for itself
		case e.StopBackground != nil && e.StopBackground(c.id) > 0:
			e.send(c.id, "Stopped the background task(s) running for this chat.")
		default:
			e.send(c.id, "Nothing is running.")
		}
	default:
		if c, ok := e.Commands[strings.TrimPrefix(cmd, "/")]; ok && strings.HasPrefix(cmd, "/") {
			e.send(chatID, c.Run(chatID, args))
			break
		}
		if ok, warn := e.lim.allowMessage(chatID, e.MessagesPerMinute); !ok {
			metrics.Inc("talaria_messages_total", "gateway", strings.ToLower(e.T.Service()), "result", "rate_limited")
			if warn {
				e.send(c.id, fmt.Sprintf("That is more than %d messages a minute, so I am ignoring some. Slow down and I will carry on.", e.MessagesPerMinute))
			}
			break
		}
		if e.Mention != nil && strings.HasPrefix(strings.TrimSpace(text), "@") {
			if reply, ok := e.Mention(chatID, text); ok {
				metrics.Inc("talaria_messages_total", "gateway", strings.ToLower(e.T.Service()), "result", "mention")
				e.send(c.id, reply)
				break
			}
		}
		metrics.Inc("talaria_messages_total", "gateway", strings.ToLower(e.T.Service()), "result", "accepted")
		if e.OnUserMessage != nil {
			e.OnUserMessage(chatID)
		}
		select {
		case c.queue <- text:
		default:
			e.send(c.id, "Too many messages queued. Wait for me to catch up.")
		}
	}
}

func (e *Engine) handlePermissions(c *chat, args []string) {
	switch {
	case e.Permissions == nil:
		e.send(c.id, "Permissions are not set up.")
	case len(args) == 1 && strings.EqualFold(args[0], "reset"):
		n, err := e.Permissions.Reset(c.id)
		switch {
		case err != nil:
			e.send(c.id, "Could not forget them: "+err.Error())
		case n == 0:
			e.send(c.id, "This chat had not always allowed anything.")
		default:
			e.send(c.id, fmt.Sprintf("Forgot %d always-allowed tool(s). The agent will ask again.", n))
		}
	default:
		e.send(c.id, e.Permissions.Describe(c.id)+"\n\n"+e.cmd("permissions")+" reset makes it ask again for everything.")
	}
}

// cmd writes a command the way users type it on this service.
// userLabel shows a person's ID the way their service writes it.
func (e *Engine) userLabel(id int64) string {
	if f, ok := e.T.(IDFormatter); ok {
		return f.FormatID(id)
	}
	return strconv.FormatInt(id, 10)
}

func (e *Engine) cmd(name string) string { return e.T.CommandPrefix() + name }

// command returns the lowercase slash command of text ("" if none), without any @botname suffix.
func command(text string) string {
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	first := strings.Fields(text)[0]
	first, _, _ = strings.Cut(first, "@")
	return strings.ToLower(first)
}

func (e *Engine) chatFor(id int64) *chat {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.chats[id]
	if !ok {
		c = &chat{id: id, queue: make(chan string, queueDepth), resume: make(chan resumeJob, queueDepth)}
		if e.Prefs != nil {
			c.profile = e.Prefs.Profile(id)
			c.envName = e.Prefs.Environment(id)
		}
		e.chats[id] = c
		e.workers.Add(1)
		go func() {
			defer e.workers.Done()
			e.worker(c)
		}()
	}
	return c
}

// History is what the chat's agent has been told so far, without the system
// prompt: what a stored conversation keeps so it can be taken up again.
// Nil when the chat has no agent yet, or it has said nothing.
func (e *Engine) History(chatID int64) []provider.Message {
	c := e.chatFor(chatID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.agent == nil {
		return append([]provider.Message(nil), c.pending...)
	}
	return c.agent.Transcript()
}

// mention finds a saved agent named at the start of a message ("@Inbox sort my mail"), matching the longest name, in any case,
// followed by a space or the end. It returns the agent and the rest of the message; there is no match when nothing follows the name.
func (e *Engine) mention(text string) (*Persona, string, bool) {
	text = strings.TrimSpace(text)
	if e.Agents == nil || !strings.HasPrefix(text, "@") {
		return nil, "", false
	}
	body := text[1:]
	var best *Persona
	for _, p := range e.Agents() {
		n := len(p.Name)
		if n == 0 || n >= len(body) || !strings.EqualFold(body[:n], p.Name) || (body[n] != ' ' && body[n] != '\n' && body[n] != '\t') {
			continue
		}
		if best == nil || n > len(best.Name) {
			p := p
			best = &p
		}
	}
	if best == nil {
		return nil, "", false
	}
	rest := strings.TrimSpace(body[len(best.Name):])
	if rest == "" {
		return nil, "", false
	}
	return best, rest, true
}

// Persona is a named agent a conversation can take on: instructions added to the model's, a model profile of its
// own, and, if ReadOnly, no tool that needs approval.
type Persona struct {
	Name     string
	System   string // what the model is told, added after its usual instructions
	Profile  string // the model profile it uses; "" follows the chat's
	ReadOnly bool
	// AllowTool, if set, says which tools this persona may use at all (its tool areas).
	AllowTool func(name string) bool
}

// SetPersona makes the chat talk with a named agent, or with the usual one when p is nil. Call it after SetHistory,
// which is what brings the conversation's own transcript back: the new instructions then replace the old ones in it.
func (e *Engine) SetPersona(chatID int64, p *Persona) {
	c := e.chatFor(chatID)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.persona = p
	c.applyPersona()
}

// Persona is the named agent the chat is talking with now, or nil.
func (e *Engine) Persona(chatID int64) *Persona {
	c := e.chatFor(chatID)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.persona
}

// applyPersona puts the persona's instructions and limits on the chat's agent. The caller holds c.mu.
func (c *chat) applyPersona() {
	if c.agent == nil {
		return
	}
	system := c.baseSystem
	if c.persona != nil && c.persona.System != "" {
		system += "\n\n" + c.persona.System
	}
	c.agent.SetSystem(system)
	c.agent.ReadOnly = c.persona != nil && c.persona.ReadOnly
	if c.persona != nil {
		c.agent.ToolAllowed = c.persona.AllowTool
	} else {
		c.agent.ToolAllowed = nil
	}
}

// SetHistory puts a stored conversation back into the chat: the running task
// stops, and the next message carries on from the stored one. Nil starts
// blank, forgetting what was there (the caller keeps it if it matters).
func (e *Engine) SetHistory(chatID int64, transcript []provider.Message) {
	c := e.chatFor(chatID)
	c.stop()
	c.mu.Lock()
	ended := c.ended
	c.mu.Unlock()
	if ended != nil { // let the stopped task finish what it is writing, so none of it lands in the conversation put in
		select {
		case <-ended:
		case <-time.After(historyWait):
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.agent == nil {
		c.pending = append([]provider.Message(nil), transcript...)
		return
	}
	c.agent.Restore(transcript)
}

// historyWait is how long a switch of conversation waits for a stopped task to finish. A task stuck in a tool past it
// still adds nothing to the new conversation (the agent knows it was replaced); it may only still show on the page.
const historyWait = 5 * time.Second

// stop cancels the running task, reporting whether there was one.
func (c *chat) stop() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel == nil {
		return false
	}
	c.cancel()
	return true
}

func (e *Engine) worker(c *chat) {
	for {
		select {
		case <-e.root.Done():
			return
		case text := <-c.queue:
			e.runOne(c, text)
		case job := <-c.resume:
			e.runOneWith(c, "", &job)
		}
	}
}

func (e *Engine) editInterval() time.Duration {
	if e.EditInterval > 0 {
		return e.EditInterval
	}
	return e.T.EditInterval()
}

func (e *Engine) runOne(c *chat, text string) { e.runOneWith(c, text, nil) }

// runOneWith runs one task: what the user wrote, or, with job, the work taken up again after the user answered a
// request that had to wait.
func (e *Engine) runOneWith(c *chat, text string, job *resumeJob) {
	if rw, ok := e.T.(RunWatcher); ok {
		rw.RunStart(c.id)
		defer rw.RunEnd(c.id) // the first defer, so the last to run: after the reply is delivered
	}
	ctx, cancel := context.WithCancel(e.root)
	ended := make(chan struct{})
	defer close(ended) // the last thing: the task has finished touching the conversation
	c.mu.Lock()
	c.cancel, c.runCtx, c.ended = cancel, ctx, ended
	if job != nil {
		c.task = job.h.Task
	} else {
		c.task = text
	}
	if c.agent == nil {
		c.agent = e.NewAgent(c.id, func(name, args string) bool { return e.askApproval(c, name, args) })
		c.baseSystem = c.agent.System
		c.applyPersona()
		c.applied, c.turns = e.defaultEnv(), 0 // a new agent starts in the default environment
		if e.Held != nil {
			c.agent.Defer = e.deferRequest(c)
			for _, h := range e.Held.DoubtfulFor(c.id) { // allowed, begun, and never known to have finished
				c.agent.MarkUncertain(h.Tool, h.Args)
			}
		}
		if len(c.pending) > 0 {
			c.agent.Restore(c.pending) // an old conversation, taken up again
			c.pending = nil
		}
	}
	a := c.agent
	// "@Researcher find the paper" hands this one message to a saved agent: its instructions, model and look-only limit
	// apply for this message, in this conversation, and the usual ones come back after. It only narrows, like talking with the agent.
	var mentioned *Persona
	if job == nil && c.persona == nil {
		if p, rest, ok := e.mention(text); ok {
			c.persona, text, mentioned = p, rest, p
			c.task = rest
			c.applyPersona()
		}
	}
	c.mu.Unlock()
	if mentioned != nil {
		defer func() {
			c.mu.Lock()
			c.persona = nil
			c.applyPersona()
			c.mu.Unlock()
		}()
		e.send(c.id, "→ "+mentioned.Name)
	}
	if job != nil {
		e.applyBackend(c, a, job.h.Task) // the model for the work being taken up again is the one that work calls for
	} else {
		e.applyBackend(c, a, text)
	}

	defer func() {
		a.OnText, a.OnRestart, a.OnToolStart, a.OnToolCall, a.OnToolArtifact = nil, nil, nil, nil, nil
		cancel()
		c.mu.Lock()
		c.cancel, c.live = nil, nil
		if c.ended == ended {
			c.ended = nil
		}
		c.mu.Unlock()
	}()

	// Typing shows from here, since starting an environment can take a while.
	stopTyping := sync.OnceFunc(e.typing(ctx, c.id))
	defer stopTyping()

	proceed, notice := e.applyEnvironment(ctx, c, a)
	if !proceed {
		return
	}

	var live *liveReply
	if e.Stream {
		live = newLiveReply(e.root, e.T, c.id, e.editInterval(), e.logf)
		a.OnText = live.onText
		a.OnRestart = live.endSegment                              // a model that gave out partway: what it said is finished, the next one starts a new message
		a.OnToolStart = func(string, string) { live.endSegment() } // text before a tool call is complete, so finish it before the tool runs
		c.mu.Lock()
		c.live = live
		c.mu.Unlock()
	}

	if tw, ok := e.T.(ToolWatcher); ok {
		before := a.OnToolStart
		a.OnToolStart = func(name, args string) {
			if before != nil {
				before(name, args)
			}
			tw.ToolStart(c.id, name)
		}
		a.OnToolCall = func(name, _, result string) { tw.ToolEnd(c.id, name, result) }
		if aw, ok := e.T.(ArtifactWatcher); ok {
			a.OnToolArtifact = func(name string, artifact json.RawMessage) { aw.ToolArtifact(c.id, name, artifact) }
		}
	}

	if job != nil {
		text = e.carryOut(ctx, c, a, *job)
	}
	if notice != "" {
		text = notice + "\n\n" + text
	}

	label := provider.Label{Source: "chat"}
	c.mu.Lock()
	label.Kind = c.lastKind
	if c.persona != nil {
		label.Agent = c.persona.Name
	}
	c.mu.Unlock()
	reply, err := a.Run(provider.WithLabel(ctx, label), text)
	stopTyping()
	c.mu.Lock()
	c.turns++
	c.mu.Unlock()

	shown := false
	if live != nil {
		shown = live.finish(reply) // also tidies a reply that /stop or an error cut short
	}
	switch {
	case ctx.Err() != nil:
		return // /stop or shutdown; the user was already told
	case err != nil:
		e.send(c.id, "Error: "+err.Error())
	case !shown:
		e.send(c.id, reply)
	}
}

func (e *Engine) typing(ctx context.Context, chatID int64) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(4 * time.Second)
		defer t.Stop()
		for {
			e.T.Typing(ctx, chatID)
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return func() { close(done) }
}

// askApproval posts Allow/Deny buttons and blocks until the user answers.
// It denies on timeout, /stop, or any send failure.
func (e *Engine) askApproval(c *chat, name, args string) bool {
	c.mu.Lock()
	ctx, live, env, ag := c.runCtx, c.live, c.applied, c.agent
	c.mu.Unlock()
	if live != nil {
		live.endSegment() // the text so far goes first; the prompt follows it
	}

	e.mu.Lock()
	token, ok := newToken(e.pending)
	if !ok {
		e.mu.Unlock()
		e.logf("approval for %s denied: no randomness for its token", name)
		return false
	}
	p := &pendingApproval{chatID: c.id, tool: name, ch: make(chan Choice, 1)}
	e.pending[token] = p
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.pending, token)
		e.mu.Unlock()
	}()

	base := agent.BaseTool(name)
	where := e.where(env, base)
	body, ok := e.approvalBody(c.id, args)
	if !ok {
		return false
	}
	text := fmt.Sprintf("Allow %s%s?\n%s", name, where, body)
	always := e.Permissions != nil && !e.Destructive && e.Permissions.Rememberable(base) && !agent.IsFlagged(name)
	msg, err := e.T.SendApproval(ctx, c.id, text, token, always)
	if err != nil {
		e.logf("approval prompt failed: %v", err)
		return false
	}

	timer := time.NewTimer(e.ApprovalTimeout)
	defer timer.Stop()
	select {
	case choice := <-p.ch:
		if choice == ChoiceAlways {
			if err := e.Permissions.Remember(c.id, base); err != nil {
				e.logf("keeping an always-allow choice failed: %v", err)
				e.send(c.id, "I could not save that choice ("+err.Error()+"), so I will ask again next time.")
			}
		}
		if choice != ChoiceDeny && !agent.IsFlagged(name) && !e.Destructive && ag != nil {
			// One approval covers the rest of the conversation for tools
			// the policy names. A flagged call never counts: outside
			// content was read, so the next one asks again.
			if sr, ok := ag.Gate.(tool.SessionRememberer); ok {
				sr.RememberSession(base)
			}
		}
		return choice != ChoiceDeny
	case <-ctx.Done():
		e.T.Edit(e.root, c.id, msg, text+"\n\nCancelled.")
	case <-timer.C:
		e.T.Edit(e.root, c.id, msg, text+"\n\nTimed out, denied.")
	}
	return false
}

// Decision is what became of a button press.
type Decision int

const (
	DecisionExpired   Decision = iota // no such request any more
	DecisionForbidden                 // not an allowed user, or not that request's chat
	DecisionRecorded                  // the answer reached the agent
	DecisionAnswered                  // the request was already answered; this press changed nothing
)

// Decide records the answer to an approval prompt. The caller then shows the
// user the outcome: MsgExpired, MsgNotAllowed, MsgAnswered, or Verdict of the
// returned choice (which differs from the one given when that button was never
// offered) with the prompt edited to match.
func (e *Engine) Decide(token string, user, chatID int64, choice Choice) (Decision, Choice) {
	e.mu.Lock()
	p := e.pending[token]
	e.mu.Unlock()
	if p == nil {
		return e.decideHeld(token, user, chatID, choice)
	}
	switch {
	case !e.Allowed[user] || chatID != p.chatID:
		return DecisionForbidden, choice
	}
	if choice == ChoiceAlways && (e.Permissions == nil || e.Destructive || agent.IsFlagged(p.tool) || !e.Permissions.Rememberable(agent.BaseTool(p.tool))) {
		choice = ChoiceAllow // no such button was offered, so no such answer is valid
	}
	select {
	case p.ch <- choice:
		return DecisionRecorded, choice
	default: // already answered: say so, rather than a verdict that contradicts what ran
		return DecisionAnswered, choice
	}
}

// tokenRand is where approval tokens come from: crypto/rand.Reader, replaced
// in tests to simulate its failure.
var tokenRand io.Reader = rand.Reader

// newToken makes the name of an approval request: unguessable, so that a button
// left on screen from before a restart, or one made up, cannot answer a new
// request. Without randomness there is no safe token, so it reports failure
// and the caller denies the approval instead of crashing the process.
func newToken(taken map[string]*pendingApproval) (string, bool) {
	for {
		var b [8]byte
		if _, err := io.ReadFull(tokenRand, b[:]); err != nil {
			return "", false
		}
		t := hex.EncodeToString(b[:])
		if _, dup := taken[t]; !dup {
			return t, true
		}
	}
}

// approvalBody is what the question shows of a call's arguments. All of it must
// be readable before the answer: a prompt that quietly cut off the end could hide
// what the user is agreeing to. What fits is shown with the question; a longer
// request is sent in full just before it; one too long to read at all is refused.
func (e *Engine) approvalBody(chatID int64, args string) (string, bool) {
	full := agent.ApprovalText(args)
	runes := []rune(full)
	if len(runes) > approvalArgsHard {
		e.send(chatID, fmt.Sprintf("I was about to ask whether to allow something with %d characters of arguments, which is more than anyone can sensibly check here, so I did not run it. Ask for something smaller, or do it from the terminal.", len(runes)))
		return "", false
	}
	fence := func(s string) string {
		if e.T.Markdown() { // show it as written: a command is full of characters that mean something to Markdown
			return "```\n" + strings.ReplaceAll(s, "```", "`\u200b``") + "\n```"
		}
		return s
	}
	if len(runes) <= approvalArgsMax {
		return fence(full), true
	}
	e.send(chatID, "The whole of what you are about to be asked to allow:\n"+fence(full))
	return fence(string(runes[:approvalArgsMax]) + "\n… (that was the start: the whole request is in the message above)"), true
}

func (e *Engine) send(chatID int64, text string) { e.Send(e.root, chatID, text) }

// Send delivers text to a chat, split to fit the service's limit. It is safe
// to call from other goroutines.
func (e *Engine) Send(ctx context.Context, chatID int64, text string) {
	if e.Outbox != nil {
		DeliverQueue(ctx, e.T, chatID, text, e.Logf, e.Outbox)
		return
	}
	Deliver(ctx, e.T, chatID, text, e.Logf)
}

// Selection reports the model profile and the environment a chat has chosen
// with /model and /env, as names; "" means the default. A job scheduled from
// the chat starts out with these.
func (e *Engine) Selection(chatID int64) (profile, environment string) {
	e.mu.Lock()
	c := e.chats[chatID]
	e.mu.Unlock()
	if c == nil {
		return "", ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.persona != nil && c.persona.Profile != "" {
		return c.persona.Profile, c.envName
	}
	return c.profile, c.envName
}

// cutAt picks where to break r so that the first part has at most limit runes,
// preferring a newline in the second half.
func cutAt(r []rune, limit int) int {
	for i := limit - 1; i > limit/2; i-- {
		if r[i] == '\n' {
			return i
		}
	}
	return limit
}

// fenceHeadroom is room kept free in each piece of a split reply, so a code
// block cut by the split can be closed at the end of one piece and reopened at
// the start of the next.
const fenceHeadroom = 24

// SplitMessage breaks text into pieces of at most limit characters, preferring
// to cut at a newline. With markdown, a code block that a cut falls inside is
// closed and reopened so every piece renders properly.
func SplitMessage(text string, limit int, markdown bool) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return []string{"(no output)"}
	}
	r := []rune(text)
	if len(r) <= limit {
		return []string{text}
	}
	if markdown {
		limit -= fenceHeadroom
	}
	var parts []string
	for len(r) > limit {
		cut := cutAt(r, limit)
		parts = append(parts, strings.TrimSpace(string(r[:cut])))
		r = []rune(strings.TrimSpace(string(r[cut:])))
	}
	parts = append(parts, string(r))
	if markdown {
		parts = balanceFences(parts)
	}
	return parts
}

// fenceState reads text from a given state and reports whether a code block is
// open at its end, and the language tag it was opened with.
func fenceState(text string, open bool, lang string) (bool, string) {
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimLeft(line, " ")
		if !strings.HasPrefix(t, "```") {
			continue
		}
		if open {
			open, lang = false, ""
		} else {
			open, lang = true, strings.TrimSpace(strings.TrimLeft(t, "`"))
		}
	}
	return open, lang
}

// balanceFences closes a code block at the end of any piece that leaves one open,
// and reopens it, with the same language, at the start of the next.
func balanceFences(parts []string) []string {
	out := make([]string, len(parts))
	open, lang := false, ""
	for i, p := range parts {
		if open {
			p = "```" + lang + "\n" + p
		}
		open, lang = fenceState(p, false, "")
		if open {
			out[i] = p + "\n```"
		} else {
			out[i] = p
		}
	}
	return out
}
