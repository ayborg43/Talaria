// Package agent runs the model <-> tools loop.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"talaria/internal/activity"
	"time"

	"talaria/internal/metrics"
	"talaria/internal/provider"
	"talaria/internal/tool"
)

const (
	defaultMaxSteps = 100
	maxToolOutput   = 32 << 10
)

// The permission layer around tools lives in the tool package, so the guard
// (which implements it) does not import the agent; these aliases keep the
// agent's API unchanged.
type (
	Action  = tool.Action
	Verdict = tool.Verdict
	Entry   = tool.Entry
	Gate    = tool.Gate
)

const (
	Allow = tool.Allow // run it
	Ask   = tool.Ask   // run it if the user approves
	Deny  = tool.Deny  // do not run it
	// HandOff does not run it: the user is asked to do it themselves.
	HandOff = tool.Handoff
)

// Labelled names a tool as a subagent's call to it appears in an approval
// prompt: "write_file (subagent notes)". BaseTool undoes it.
func Labelled(tool, label string) string { return tool + " (subagent " + label + ")" }

// afterOutside marks an approval prompt that is asked only because the conversation
// has read outside content.
const afterOutside = " (after reading outside content)"

// Flagged names a tool as it appears in a prompt that is asked because of what the
// conversation has read.
func Flagged(tool string) string { return tool + afterOutside }

// IsFlagged reports whether a prompt's tool name came from Flagged.
func IsFlagged(name string) bool { return strings.Contains(name, afterOutside) }

// BaseTool is the tool a possibly Labelled or Flagged name refers to.
func BaseTool(name string) string {
	name = strings.Replace(name, afterOutside, "", 1)
	if i := strings.Index(name, " (subagent "); i > 0 {
		return name[:i]
	}
	return name
}

// AskMode says which tool calls ask the user first.
type AskMode int

const (
	// AskRisky: every call a tool marks as needing approval, and, once outside content has been read, calls that could
	// send something out. The strict way, and the default for an Agent built by hand.
	AskRisky AskMode = iota
	// AskDestructive: only a call that deletes something or posts in public (see tool.Risk). Everything else runs.
	AskDestructive
)

// Request is a call that needs the user's permission before it runs.
type Request struct {
	Name    string // the tool as the user is told of it: with a subagent's label, or marked as flagged
	Tool    string // the tool's own name
	Args    string // the call's arguments, as the model wrote them: what is run if it is allowed
	Shown   string // what the user is asked about: a description of the call, else its arguments
	Why     string // what makes it need permission ("This deletes something."), if known
	Flagged bool   // asked only because outside content was read earlier
}

// Agent holds one conversation and drives it to a final answer.
type Agent struct {
	// NoNotes says this conversation is given none of the person's own notes or history (a project's staff member):
	// the runtime keeps them out of its prompt, its tools and its subagents.
	NoNotes  bool
	Provider provider.Provider
	Model    string
	Tools    *tool.Registry
	System   string
	MaxSteps int
	// ToolTimeout bounds one tool call; default 10 minutes. A tool that
	// ignores cancellation cannot be killed, so when the time is up the call
	// is abandoned and the model is told it timed out, instead of wedging the
	// chat behind it. The run's own remaining time stretches the default, so a
	// long job budget is not cut short by it.
	ToolTimeout time.Duration
	// Context, if set, returns extra text for the system prompt. It is asked for
	// on every model call and is not kept in the conversation, so it can change
	// as the conversation goes on (for instance when the user moves the agent's
	// tools to another environment) without the history ever contradicting it.
	Context func() string

	// Ask says which calls ask the user first. The zero value is the strict way.
	Ask AskMode
	// Approve is asked before any call the Gate says to ask about (by default,
	// tools with NeedsApproval). Nil means deny.
	Approve func(name, args string) bool
	// Defer, if set, is offered a call that needs permission before Approve is asked. A front end that can keep
	// the request until the user answers (a chat, which may be closed and reopened) keeps it and returns a note
	// for the model, so the conversation goes on instead of waiting; the call is run later with CallApproved if
	// it is allowed. ok=false means it could not keep it, and Approve is asked as usual.
	Defer func(ctx context.Context, r Request) (note string, ok bool)
	// Handoff, if set, is how the agent asks the user to take over the browser for a login, a code or a check, and
	// waits for them. It is set only by a front end that has a page to show the tab on; unset means no such tool.
	Handoff func(ctx context.Context, reason, url string) (outcome string, err error)
	// Gate, if set, rules on every tool call, scrubs results and keeps a record.
	Gate Gate
	// BeforeModel, if set, is asked before every request to the model, and may refuse it: this is
	// where a budget on model calls is enforced.
	BeforeModel func(context.Context) error
	// GuardUntrusted makes calls that could send something out ask first once this
	// conversation has read outside content (see tool.Tool.Untrusted and Egress),
	// whatever would normally be allowed, except where a permission rule in the
	// config says "allow": that is the user's own explicit choice.
	GuardUntrusted bool
	// Label names this agent in the record when it is a subagent.
	Label string
	// ReadOnly refuses, without asking anyone and whatever the permission rules or Approve would say, every call to a
	// tool that needs approval: what is left is the tools that only read. It is for a conversation the user has set
	// to look and not touch.
	ReadOnly bool
	// ToolAllowed, if set, says whether a tool is available to this agent at all: a saved agent's scopes use
	// it to leave whole tool areas (mail, the browser, the shell) closed. A tool it refuses is not offered to
	// the model, and a call to it anyway is refused.
	ToolAllowed func(name string) bool
	// RefuseRisky refuses, without asking anyone, any call whose risk is deleting or posting, even if Approve would
	// allow it: for a run whose approver says yes to ordinary clicks but must never do those.
	RefuseRisky bool
	// Interject, if set, is asked before every request to the model and returns things the user has said since the
	// last one (a note to a running background task). Each becomes a user message, so the model reads it at the
	// next step instead of when the task ends.
	Interject func() []string
	// OnToolStart, if set, is called just before a tool runs, after any approval.
	// Parallel tools run at once, so it may be called from several goroutines.
	OnToolStart func(name, args string)
	// OnToolCall, if set, is told about each tool call and its outcome.
	OnToolCall func(name, args, result string)
	// OnToolArtifact, if set, is given the typed record a tool returned beside its text (see tool.Result.Artifact),
	// just before OnToolCall for the same call. It is for a front end to show the result as what it is; the model
	// never sees it.
	OnToolArtifact func(name string, artifact json.RawMessage)
	// OnMessage, if set, sees every message added to the conversation (for persistence).
	OnMessage func(provider.Message)
	// Activity, if set, is told about the subagents this agent starts, for a front end that shows who is working.
	Activity activity.Sink
	// OnText, if set, makes the model stream: it receives reply text as it is
	// generated, including text said before tool calls.
	OnText func(delta string)
	// OnRestart is told when the model that was streaming gave out and another one starts the answer again.
	OnRestart func()
	// CompactAt is how many characters of conversation the model is sent before the older turns are replaced by a
	// summary (see compress.go). 0 never summarizes.
	CompactAt int
	// OfferSkillAfter is how many tool calls one run may make before the model is reminded that it can offer to save
	// the task as a skill (see skillOffer). 0 never. It is for a conversation with a person in it, who can say yes:
	// the offer is one line in the reply, and saving still asks.
	OfferSkillAfter int

	messages []provider.Message
	// hist guards messages against a front end reading or replacing them while a run adds to them (a page opening the
	// chat's history mid-reply, or switching conversations). runGen is the generation a run started in: once Restore
	// puts another conversation in, a run still finishing adds nothing more to it.
	hist   *histState
	runGen int64
	// summary stands for the first summaryN messages after the system prompt, in what the model is sent; the stored
	// conversation is whole. compactSkipUntil holds off another try after a summary failed.
	summary          string
	summaryN         int
	compactSkipUntil int
	tainted          int32 // set once an untrusted tool has run; atomic, as parallel tools update it
	acted            int32 // set once a call that changes or sends something has run; atomic, for the same reason
	// unsure is the calls of this conversation that ended without a clear answer (see tool.Uncertain). It is made
	// before the agent is copied for a call the user approved, so the copy and the original share it.
	unsure *unsureSet
	// offering is set for the rest of a run once it has gone on long enough to be worth offering as a skill; lastOffer
	// is when that last happened, so a long conversation is not asked about every task.
	offering  bool
	lastOffer time.Time
}

// Acted reports whether this conversation has run a call that changes or sends something: a command, a file
// written, a mail sent, a click in the browser, a post. A run that has acted and then fails is not safe to
// simply run again, since whatever it did would be done twice.
func (a *Agent) Acted() bool { return atomic.LoadInt32(&a.acted) == 1 }

// unsureSet remembers the calls whose outcome is not known, by name and arguments.
type unsureSet struct {
	mu sync.Mutex
	m  map[string]bool
}

var unsureInit sync.Mutex // guards making the set, which a parallel call and its siblings may do together

type histState struct {
	mu  sync.Mutex
	gen int64
}

// histOf is the agent's history lock, made on first use; copies of the agent share it.
func (a *Agent) histOf() *histState {
	unsureInit.Lock()
	defer unsureInit.Unlock()
	if a.hist == nil {
		a.hist = &histState{}
	}
	return a.hist
}

// history is the messages as they are now, for the run's own reads.
func (a *Agent) history() []provider.Message {
	h := a.histOf()
	h.mu.Lock()
	defer h.mu.Unlock()
	return a.messages
}

func (a *Agent) unsureCalls() *unsureSet {
	unsureInit.Lock()
	defer unsureInit.Unlock()
	if a.unsure == nil {
		a.unsure = &unsureSet{m: map[string]bool{}}
	}
	return a.unsure
}

// MarkUncertain records that a call, by tool and arguments, ended without a clear answer in an earlier run of the
// program: it will not be run again on the model's say-so, only if the user approves it anew. The chat service uses
// it for a call that was running when it stopped.
func (a *Agent) MarkUncertain(name, args string) { a.unsureCalls().add(callKey(name, args)) }

// WasUncertain reports whether a call, by tool and arguments, has ended without a clear answer in this conversation.
func (a *Agent) WasUncertain(name, args string) bool {
	return a.unsureCalls().has(callKey(name, args))
}

func (u *unsureSet) has(key string) bool { u.mu.Lock(); defer u.mu.Unlock(); return u.m[key] }
func (u *unsureSet) add(key string)      { u.mu.Lock(); u.m[key] = true; u.mu.Unlock() }
func (u *unsureSet) drop(key string)     { u.mu.Lock(); delete(u.m, key); u.mu.Unlock() }

// callKey names a call by its tool and its arguments with the keys in a fixed order, so the same call written
// with its arguments in another order is the same call.
func callKey(name, args string) string {
	var v any
	if json.Unmarshal([]byte(args), &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			args = string(b)
		}
	}
	return name + "\x00" + args
}

const (
	// unsureNote is what the model is told when a call that changes or sends something ended without a clear answer.
	unsureNote = " The call may already have taken effect, so do not repeat it. Find out whether it did (look in the service itself: " +
		"the Sent folder, the timeline, the file) and tell the user what you found. It will not run again unless the user approves it."
	// unsureWhy is what the user is told when asked about that same call again.
	unsureWhy = "An earlier attempt at exactly this ended without a clear answer, so it may already have happened. Check first; allow it only if it did not."
	// unsureRefused is what the model is told when that approval is not given, or cannot be asked for.
	unsureRefused = "error: not run: an earlier attempt at exactly this call ended without a clear answer, so it may already have happened, " +
		"and doing it again could do it twice. Find out whether it did, and tell the user. Do not look for another way to do the same thing."
)

// MarkActed records that something was changed or sent on this conversation's behalf, as when a helper it
// started did so.
func (a *Agent) MarkActed() { atomic.StoreInt32(&a.acted, 1) }

// acts says whether a call is one that changes or sends something, by the tool's own account: it asks for
// approval, it deletes or posts, or it is a connected service's tool that could send something out.
func acts(t tool.Tool, name string, args json.RawMessage) bool {
	switch {
	case t.NeedsApproval, t.NeedsApprovalFor != nil && t.NeedsApprovalFor(args), t.RiskOf(args) != 0:
		return true
	case strings.HasPrefix(name, "mcp_") && t.Egress != nil && t.Egress(args):
		return true
	}
	return false
}

// MarkUntrusted records that the conversation has taken in text from outside, as
// when a watch hands the model what a service returned.
func (a *Agent) MarkUntrusted() { atomic.StoreInt32(&a.tainted, 1) }

// ReadOutside reports whether the conversation has taken in outside content.
func (a *Agent) ReadOutside() bool { return atomic.LoadInt32(&a.tainted) == 1 }

func (a *Agent) add(m provider.Message) {
	h := a.histOf()
	h.mu.Lock()
	if a.runGen != h.gen { // another conversation was put in while this run went on: it is not this run's to add to
		h.mu.Unlock()
		return
	}
	a.messages = append(a.messages, m)
	h.mu.Unlock()
	if a.OnMessage != nil {
		a.OnMessage(m)
	}
}

// Transcript is the conversation so far, without the system prompt: what a
// stored conversation keeps so it can be taken up again later, with the
// current notes and skills read fresh when it is.
func (a *Agent) Transcript() []provider.Message {
	msgs := a.history()
	out := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == provider.RoleSystem {
			continue
		}
		out = append(out, m)
	}
	return out
}

// Restore takes up a stored transcript again, in place of whatever this
// conversation held. The agent's own system prompt is read fresh, so what is
// stored never carries a stale one.
func (a *Agent) Restore(transcript []provider.Message) {
	msgs := make([]provider.Message, 0, len(transcript)+1)
	if a.System != "" {
		msgs = append(msgs, provider.Message{Role: provider.RoleSystem, Content: a.System})
	}
	tainted := false
	for _, m := range a.settled(transcript) {
		if m.Role == provider.RoleSystem {
			continue // never a stored one: the system prompt is read fresh above
		}
		if m.Role == provider.RoleTool {
			tainted = true // the conversation has taken in outside content before
		}
		msgs = append(msgs, m)
	}
	h := a.histOf()
	h.mu.Lock()
	a.messages = msgs
	h.gen++ // a run still finishing on the old conversation adds nothing to this one
	a.resetSummary()
	h.mu.Unlock()
	if tainted {
		atomic.StoreInt32(&a.tainted, 1)
	}
}

// Said to the model about a call that was asked for and has no recorded answer because the program stopped.
const (
	interruptedNote = "error: the program stopped before this call finished, so there is no result. It did not necessarily fail: run it again only if it is still needed."
	interruptedActs = "error: the program stopped while this call ran, so it is not known whether it took effect. It may already have happened: do not repeat it. " +
		"Find out whether it did (look in the service itself: the Sent folder, the timeline, the file) and tell the user what you found. It will not run again unless the user approves it."
)

// settled gives a stored transcript an answer for every call in it. A conversation is stored message by message, so
// a stop can leave a turn whose calls were asked for and never answered: a model refuses a history like that, and,
// worse, would never learn that a call which sends or changes something may have been made. A call that acts is
// marked uncertain, so it is not run again unless the user approves; others are told to be run again if still needed.
func (a *Agent) settled(transcript []provider.Message) []provider.Message {
	answered := map[string]bool{}
	for _, m := range transcript {
		if m.Role == provider.RoleTool {
			answered[m.ToolCallID] = true
		}
	}
	var out []provider.Message
	for _, m := range transcript {
		out = append(out, m)
		if m.Role != provider.RoleAssistant || len(m.ToolCalls) == 0 {
			continue
		}
		// The answers belong straight after the message that asked: put the missing ones there.
		for _, call := range m.ToolCalls {
			if answered[call.ID] {
				continue
			}
			note := interruptedNote
			if a.Tools == nil {
				// no registry to ask: it cannot be told what the call does, so it is treated as one that might act
				a.MarkUncertain(call.Name, call.Arguments)
				note = interruptedActs
			} else if t, ok := a.Tools.Get(call.Name); ok && acts(t, call.Name, json.RawMessage(call.Arguments)) {
				a.MarkUncertain(call.Name, call.Arguments)
				note = interruptedActs
			}
			// The answers already stored for this turn follow it; ours are put before them, which is as valid.
			out = append(out, provider.Message{Role: provider.RoleTool, ToolCallID: call.ID, Content: note})
		}
	}
	return out
}

// Run appends the user's input, loops until the model answers without tool
// calls, and returns that final answer. History is kept across calls.
// toolSpecs is the tools offered to the model: everything registered, minus any ToolAllowed closes off.
func (a *Agent) toolSpecs() []provider.ToolSpec {
	specs := a.Tools.Specs()
	if a.ToolAllowed == nil {
		return specs
	}
	out := specs[:0]
	for _, s := range specs {
		if a.ToolAllowed(s.Name) {
			out = append(out, s)
		}
	}
	return out
}

func (a *Agent) Run(ctx context.Context, input string) (string, error) {
	h := a.histOf()
	h.mu.Lock()
	a.runGen = h.gen
	if len(a.messages) == 0 && a.System != "" {
		a.messages = append(a.messages, provider.Message{Role: provider.RoleSystem, Content: a.System})
	}
	h.mu.Unlock()
	a.add(provider.Message{Role: provider.RoleUser, Content: input})

	steps := a.MaxSteps
	if steps <= 0 {
		steps = defaultMaxSteps
	}
	emptyRetried := false
	a.offering = false
	calls, saved := 0, false

	for i := 0; i < steps; i++ {
		if a.BeforeModel != nil {
			if err := a.BeforeModel(ctx); err != nil {
				return "", err
			}
		}
		if a.Interject != nil {
			for _, said := range a.Interject() {
				a.add(provider.Message{Role: provider.RoleUser, Content: "The user adds, while you are working: " + said})
			}
		}
		a.compact(ctx)
		began := time.Now()
		reply, err := a.Provider.Chat(ctx, provider.Request{
			Model:     a.Model,
			Messages:  a.requestMessages(),
			Tools:     a.toolSpecs(),
			OnText:    a.OnText,
			OnRestart: a.OnRestart,
		})
		result := "ok"
		if err != nil {
			result = "error"
		}
		metrics.Inc("talaria_model_calls_total", "result", result)
		metrics.Observe("talaria_model_call", time.Since(began))
		if err != nil {
			return "", err
		}
		if len(reply.ToolCalls) == 0 && strings.TrimSpace(reply.Content) == "" {
			// An empty final answer is a model hiccup, not a reply: ask once more, without keeping
			// the empty message in history. Twice empty is reported as what it is, so the user sees
			// an explanation instead of a bare "(no output)".
			if !emptyRetried {
				emptyRetried = true
				continue
			}
			const msg = "The model returned an empty answer twice, so there is nothing to show. Try sending that again, or switch model in Settings."
			reply.Content = msg
			a.add(reply)
			return msg, nil
		}
		a.add(reply)
		if len(reply.ToolCalls) == 0 {
			return reply.Content, nil
		}

		a.runCalls(ctx, reply.ToolCalls)
		calls += len(reply.ToolCalls)
		for _, c := range reply.ToolCalls {
			saved = saved || BaseTool(c.Name) == "skill_save"
		}
		a.considerSkillOffer(calls, saved)
	}
	return "", fmt.Errorf("stopped after %d steps without a final answer", steps)
}

// requestMessages is the conversation as the model should see it: the stored
// history, with Context added to the system prompt.
func (a *Agent) requestMessages() []provider.Message {
	history := a.dropOldImages(a.withSummary())
	extra := ""
	if a.Context != nil {
		extra = a.Context()
	}
	if a.offering {
		extra += skillOffer(a.OfferSkillAfter)
	}
	if extra == "" {
		return history
	}
	msgs := slices.Clone(history) // the history itself stays as it was
	if len(msgs) > 0 && msgs[0].Role == provider.RoleSystem {
		msgs[0].Content += "\n\n" + extra
		return msgs
	}
	return append([]provider.Message{{Role: provider.RoleSystem, Content: extra}}, msgs...)
}

// maxImagesKept is how many of the most recent pictures the model is sent. A
// picture costs far more than the text around it, and the model has long since
// acted on an old screenshot; the stored conversation keeps them all.
const maxImagesKept = 2

const oldImageNote = "[an earlier image was left out to save space]"

// dropOldImages returns msgs with only the newest pictures left in.
func (a *Agent) dropOldImages(msgs []provider.Message) []provider.Message {
	keep := maxImagesKept
	var out []provider.Message
	for i := len(msgs) - 1; i >= 0; i-- {
		if len(msgs[i].Images) == 0 {
			continue
		}
		if keep > 0 {
			keep -= len(msgs[i].Images)
			continue
		}
		if out == nil {
			out = slices.Clone(msgs) // copy only when something must change
		}
		out[i].Images = nil
		out[i].Content = strings.TrimSpace(out[i].Content + "\n" + oldImageNote)
	}
	if out == nil {
		return msgs
	}
	return out
}

// runCalls executes one turn's tool calls. A run of consecutive Parallel tools
// goes at once; everything else runs one at a time, in order. Results are
// recorded in the order the model asked for them either way.
func (a *Agent) runCalls(ctx context.Context, calls []provider.ToolCall) {
	finish := func(call provider.ToolCall, result execResult) {
		if a.OnToolArtifact != nil && len(result.artifact) > 0 {
			a.OnToolArtifact(call.Name, result.artifact)
		}
		if a.OnToolCall != nil {
			a.OnToolCall(call.Name, call.Arguments, result.text)
		}
		a.add(provider.Message{Role: provider.RoleTool, ToolCallID: call.ID, Content: result.text, Images: result.images})
	}

	// Before any runs, so calls made together are judged together. A tool that could itself send something
	// out is left to mark the conversation when it has run: marking it first would make it ask about itself.
	for _, call := range calls {
		if t, ok := a.Tools.Get(call.Name); ok && t.Untrusted && t.Egress == nil {
			a.MarkUntrusted()
		}
	}
	for i := 0; i < len(calls); {
		j := i
		for j < len(calls) && a.parallel(calls[j]) {
			j++
		}
		if j-i < 2 { // nothing to overlap with
			finish(calls[i], a.execute(ctx, calls[i]))
			i++
			continue
		}

		results := make([]execResult, j-i)
		var wg sync.WaitGroup
		for k := i; k < j; k++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[k-i] = a.execute(ctx, calls[k])
			}()
		}
		wg.Wait()
		for k := i; k < j; k++ {
			finish(calls[k], results[k-i])
		}
		i = j
	}
}

func (a *Agent) parallel(call provider.ToolCall) bool {
	t, ok := a.Tools.Get(call.Name)
	return ok && t.Parallel
}

// Call runs one tool call that did not come from the model, through the same
// rules as one that did (the Gate's verdict, scrubbing, the activity log), but
// without ever asking anyone: a call that would need approval is refused. A
// watch uses it to poll a service on its own. An error is the tool's own
// message, or why it was refused.
func (a *Agent) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	quiet := *a
	quiet.Approve = nil
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	res := quiet.execute(ctx, provider.ToolCall{ID: "direct", Name: name, Arguments: string(args)})
	if quiet.Acted() {
		a.MarkActed()
	}
	if msg, failed := strings.CutPrefix(res.text, "error: "); failed {
		return "", errors.New(msg)
	}
	return res.text, nil
}

// execResult is what one tool call came to: text, and any pictures.
type execResult struct {
	text     string
	images   []provider.Image
	artifact json.RawMessage // a typed record for a front end; never sent to the model
}

// execute never returns an error: failures go back to the model as text so it can recover.
func (a *Agent) execute(ctx context.Context, call provider.ToolCall) execResult {
	return a.executeAs(ctx, call, false)
}

// CallApproved runs a call the user has already allowed, without asking again. The permission rules still apply: a
// tool a rule denies is not run because someone once said yes.
func (a *Agent) CallApproved(ctx context.Context, name string, args json.RawMessage) (string, error) {
	a.unsureCalls() // before the copy, so what the copy learns about an uncertain call is kept
	quiet := *a
	quiet.Approve, quiet.Defer = nil, nil
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	res := quiet.executeAs(ctx, provider.ToolCall{ID: "approved", Name: name, Arguments: string(args)}, true)
	if quiet.Acted() {
		a.MarkActed()
	}
	if msg, failed := strings.CutPrefix(res.text, "error: "); failed {
		return "", errors.New(msg)
	}
	return res.text, nil
}

// executeAs runs one call. approved says the user has already allowed exactly this call.
func (a *Agent) executeAs(ctx context.Context, call provider.ToolCall, approved bool) (res execResult) {
	entry := Entry{Tool: call.Name, Args: call.Arguments, Label: a.Label, Status: "not run"}
	defer func() {
		metrics.Inc("talaria_tool_calls_total", "status", strings.ReplaceAll(entry.Status, " ", "_"))
		entry.Result = res.text
		if a.Gate != nil {
			a.Gate.Record(entry)
		}
	}()

	t, ok := a.Tools.Get(call.Name)
	if !ok {
		entry.Via = "unknown tool"
		return execResult{text: fmt.Sprintf("error: unknown tool %q", call.Name)}
	}
	if a.ToolAllowed != nil && !a.ToolAllowed(call.Name) {
		entry.Via = "agent scope"
		return execResult{text: "error: " + call.Name + " is outside this agent's tool areas, so it is not available: say what you found, and what you would do if it were allowed"}
	}

	if t.LogArgs != nil {
		entry.Args = t.LogArgs([]byte(call.Arguments))
	}
	if t.Check != nil { // a call that cannot work is refused before it is put to anyone
		if err := t.Check(json.RawMessage(call.Arguments)); err != nil {
			entry.Via, entry.Status = "check", "error"
			return execResult{text: a.scrub("error: " + err.Error())}
		}
	}
	entry.Acts = acts(t, call.Name, json.RawMessage(call.Arguments))
	needs := t.NeedsApproval || (t.NeedsApprovalFor != nil && t.NeedsApprovalFor(json.RawMessage(call.Arguments)))
	if a.ReadOnly && needs {
		return execResult{text: "error: this conversation is read-only, so " + call.Name + " is not available: say what you found, and what you would do if it were allowed"}
	}
	risk := t.RiskOf(json.RawMessage(call.Arguments))
	if a.Ask == AskDestructive {
		needs = risk != 0 // what a tool would rather be asked about does not matter: only deleting and posting do
	}
	verdict := Verdict{Via: "auto"}
	if a.Gate != nil {
		verdict = a.Gate.Verdict(call.Name, needs)
	} else if needs {
		verdict.Action = Ask
	}
	flagged := false
	if a.GuardUntrusted && verdict.Action == Allow && verdict.Via != "rule" && a.ReadOutside() && t.Egress != nil && t.Egress(json.RawMessage(call.Arguments)) {
		verdict = Verdict{Action: Ask, Via: "outside content"}
		flagged = true
	}
	// A call that changes or sends something and ended without a clear answer may have happened: the same call is
	// never run again on the model's say-so, whatever a rule or an earlier yes allowed. The user can approve it anew.
	key, repeat := "", false
	if entry.Acts {
		key = callKey(call.Name, call.Arguments)
		if !approved && (verdict.Action == Allow || verdict.Action == Ask) && a.unsureCalls().has(key) {
			verdict, repeat = Verdict{Action: Ask, Via: "uncertain earlier"}, true
			flagged = false
		}
	}
	entry.Via, entry.Rule = verdict.Via, verdict.Rule
	switch verdict.Action {
	case Deny:
		return execResult{text: "error: the permission rules do not allow this tool"}
	case HandOff:
		return a.handOff(ctx, call, &entry)
	case Ask:
		if !flagged && !repeat {
			entry.Via = "prompt"
		}
		shown := call.Arguments
		if t.Describe != nil { // what the user is asked about is what the call will do, not its raw arguments
			if d := t.Describe([]byte(call.Arguments)); d != "" {
				shown = d
			}
		}
		name := call.Name
		if flagged {
			name = Flagged(name)
		}
		switch {
		case approved:
			entry.Via = "approved"
		default:
			if a.Defer != nil {
				why := risk.Note()
				if repeat {
					why = unsureWhy + " " + why
				}
				if note, ok := a.Defer(ctx, Request{Name: name, Tool: call.Name, Args: call.Arguments, Shown: shown, Why: why, Flagged: flagged}); ok {
					metrics.Inc("talaria_approvals_total", "decision", "deferred")
					entry.Status = "waiting for permission"
					return execResult{text: note}
				}
			}
			if repeat && (a.Approve == nil || a.RefuseRisky) { // nobody can be asked: it is not run
				metrics.Inc("talaria_approvals_total", "decision", "denied")
				return execResult{text: unsureRefused}
			}
			if a.RefuseRisky && risk != 0 {
				metrics.Inc("talaria_approvals_total", "decision", "denied")
				return execResult{text: "error: this needs the user's approval (" + strings.TrimSpace(risk.Note()) + "), which this run may not do: nobody is there to give it"}
			}
			if a.Approve == nil || !a.Approve(name, shown) {
				metrics.Inc("talaria_approvals_total", "decision", "denied")
				if repeat {
					return execResult{text: unsureRefused}
				}
				return execResult{text: "error: the user denied this tool call"}
			}
			metrics.Inc("talaria_approvals_total", "decision", "allowed")
		}
	}
	entry.Allowed = true

	defer func() { // a crashing tool must not take the whole agent down
		if r := recover(); r != nil {
			entry.Status = "error"
			res = execResult{text: fmt.Sprintf("error: the tool crashed: %v", r)}
		}
	}()
	if a.OnToolStart != nil {
		a.OnToolStart(call.Name, call.Arguments)
	}
	if acts(t, call.Name, json.RawMessage(call.Arguments)) {
		a.MarkActed() // before it runs: a call that fails or is cut off half way may still have done its work
	}
	start := time.Now()
	out, err := a.executeTool(ctx, t, call.Arguments)
	entry.Took = time.Since(start)
	if err != nil {
		entry.Status = "error"
		if entry.Acts && tool.IsUncertain(err) {
			entry.Status = "uncertain"
			a.unsureCalls().add(key)
			return execResult{text: a.scrub("error: it is not known whether this took effect: " + err.Error() + "." + unsureNote)}
		}
		return execResult{text: a.scrub("error: " + err.Error())}
	}
	entry.Status = "ok"
	if entry.Acts {
		a.unsureCalls().drop(key) // it ran, with the user's say-so, and answered: no longer in doubt
	}
	if t.Untrusted {
		a.MarkUntrusted()
	}
	text := a.scrub(out.Text) // before cutting, so a secret is never left half-shown
	if len(text) > maxToolOutput {
		text = text[:maxToolOutput] + "\n[truncated]"
	}
	return execResult{text: text, images: out.Images, artifact: a.scrubArtifact(out.Artifact)}
}

// maxArtifact bounds the typed record a tool may hand a front end.
const maxArtifact = 8 << 10

// scrubArtifact removes known secrets from a tool's typed record, as from its text, and drops a record that is
// too big or is no longer JSON once scrubbed: the text result is always there to fall back on.
func (a *Agent) scrubArtifact(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || len(raw) > maxArtifact {
		return nil
	}
	out := json.RawMessage(a.scrub(string(raw)))
	if !json.Valid(out) {
		return nil
	}
	return out
}

func (a *Agent) scrub(s string) string {
	if a.Gate == nil {
		return s
	}
	return a.Gate.Scrub(s)
}

// defaultToolTimeout bounds one tool call when nothing else does: a chat's
// tools run without a deadline, and a tool that ignores cancellation must not
// wedge the chat behind it forever.
const defaultToolTimeout = 10 * time.Minute

// toolTimeout is how long one tool call may take: an explicit ToolTimeout, or
// the default stretched to the run's own remaining time, so a long job budget
// is not cut short by it.
func (a *Agent) toolTimeout(ctx context.Context) time.Duration {
	if a.ToolTimeout > 0 {
		return a.ToolTimeout
	}
	timeout := defaultToolTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > timeout {
			timeout = remaining
		}
	}
	return timeout
}

// executeTool runs one tool call with a timeout. A tool that ignores
// cancellation cannot be killed — nothing stops a goroutine — so when the time
// is up the call is abandoned: the model is told it timed out and the chat
// moves on, while the stray goroutine keeps the cancelled context and ends
// whenever it ends. A crash in the tool is reported, never propagated.
func (a *Agent) executeTool(ctx context.Context, t tool.Tool, args string) (tool.Result, error) {
	timeout := a.toolTimeout(ctx)
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type outcome struct {
		out tool.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- outcome{err: tool.Uncertain(fmt.Errorf("the tool crashed: %v", r))}
			}
		}()
		out, err := t.Execute(tctx, []byte(args))
		done <- outcome{out, err}
	}()
	select {
	case o := <-done:
		if o.err != nil && tctx.Err() != nil {
			// It failed as it was being cut off: a tool that gives up when its context ends reports that as its own
			// error, and the request may already have gone out.
			return o.out, tool.Uncertain(o.err)
		}
		return o.out, o.err
	case <-tctx.Done():
		if ctx.Err() != nil { // the run itself ended; the timeout did not fire
			return tool.Result{}, tool.Uncertain(ctx.Err())
		}
		return tool.Result{}, tool.Uncertain(fmt.Errorf("timed out after %s", timeout))
	}
}

// handOff is a call whose rule says the user does it themselves: nothing is run. If the front end can ask, the user
// gets a card saying what to do and the agent waits until they say they did it, skipped it, or wrote in the chat;
// where nobody can be asked (a scheduled job, a chat service with no page) the agent is told to say what the user
// must do.
func (a *Agent) handOff(ctx context.Context, call provider.ToolCall, entry *Entry) execResult {
	entry.Via = "rule"
	shown := call.Arguments
	if t, ok := a.Tools.Get(call.Name); ok && t.Describe != nil {
		if d := t.Describe([]byte(call.Arguments)); d != "" {
			shown = d
		}
	}
	shown = plainArgs(strings.TrimSpace(shown))
	if len(shown) > 600 {
		shown = shown[:600] + "…"
	}
	if a.Handoff == nil {
		entry.Status = "handed off"
		return execResult{text: "error: the user has set this kind of action to be done by them, not by you, and nobody can be asked here. Do not do it: tell them exactly what to do: " + shown}
	}
	metrics.Inc("talaria_approvals_total", "decision", "handoff")
	entry.Status = "handed off"
	outcome, err := a.Handoff(ctx, "Do this yourself: "+shown, "")
	if err != nil {
		return execResult{text: "error: " + err.Error()}
	}
	switch outcome {
	case tool.HandoffDone:
		return execResult{text: "The user says they did this themselves, as their rules require. It was not done by you: do not do it again, and check the result if it matters before going on."}
	case tool.HandoffSkip:
		return execResult{text: "The user chose not to do this. Do not ask again for the same thing: carry on without it, or say what you could not do."}
	case tool.HandoffReplied:
		return execResult{text: "The user wrote in the chat instead of doing it: their message comes next. The action was not done."}
	}
	return execResult{text: "Nobody answered in time, and the action was not done. Tell the user what is waiting, and ask again only if they come back."}
}

// plainArgs writes a call's raw JSON arguments as "name: value" lines, for a person to read: a tool with no
// description of its own would otherwise show {"command": "..."}. Anything that is not a plain object is left as it is.
func plainArgs(s string) string {
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) != nil || len(m) == 0 {
		return s
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		default:
			raw, _ := json.Marshal(v)
			fmt.Fprintf(&b, "%s: %s\n", k, raw)
		}
	}
	return strings.TrimSpace(b.String())
}

// Safe is text with known secrets removed, as it is before it is logged or kept: for a front end that writes down
// what the agent did.
func (a *Agent) Safe(s string) string { return a.scrub(s) }

// SetSystem changes the system prompt in the middle of a conversation: the next request to the model carries the new
// one, and what was said so far stays.
func (a *Agent) SetSystem(s string) {
	a.System = s
	h := a.histOf()
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case len(a.messages) > 0 && a.messages[0].Role == provider.RoleSystem && s != "":
		next := append([]provider.Message(nil), a.messages...) // a copy: a reader may hold the old slice
		next[0].Content = s
		a.messages = next
	case len(a.messages) > 0 && a.messages[0].Role == provider.RoleSystem:
		a.messages = a.messages[1:]
	case len(a.messages) > 0 && s != "":
		a.messages = append([]provider.Message{{Role: provider.RoleSystem, Content: s}}, a.messages...)
	}
}

// skillOfferGap is how long after one reminder the next may come: a person who runs several long tasks in an hour is
// offered one skill, not one each.
const skillOfferGap = 2 * time.Hour

// considerSkillOffer starts the reminder once a run has made enough calls, if it can be acted on: the skill tool is
// there and not refused, the run is not read-only or a subagent's, the model has not already saved one, and none was
// asked about lately. The reminder is added to the system prompt for the rest of the run and is not kept in the history.
func (a *Agent) considerSkillOffer(calls int, saved bool) {
	if a.OfferSkillAfter <= 0 || calls < a.OfferSkillAfter || a.offering || saved || a.ReadOnly || a.Label != "" {
		return
	}
	if time.Since(a.lastOffer) < skillOfferGap {
		return
	}
	if a.Tools == nil {
		return
	}
	if _, ok := a.Tools.Get("skill_save"); !ok || (a.ToolAllowed != nil && !a.ToolAllowed("skill_save")) {
		return
	}
	a.offering = true
	a.lastOffer = time.Now()
}

// skillOffer is the reminder. It asks for one line and nothing else, so a task that was a one-off costs the person nothing.
func skillOffer(calls int) string {
	return fmt.Sprintf("\n\nThis task has now taken %d or more tool calls. If it went well and could plausibly come up again, "+
		"end your final reply with ONE line offering to save it as a skill, and do nothing more about it until the person says yes "+
		"(skill_view save-what-worked says how). If it was a one-off, or went badly, say nothing about skills.", calls)
}
