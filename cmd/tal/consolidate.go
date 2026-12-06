package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"talaria/internal/agent"
	"talaria/internal/app"
	"talaria/internal/gateway/chat"
	"talaria/internal/memory"
	"talaria/internal/provider"
	"talaria/internal/tool"
)

// The memory review. Nothing else makes learning happen: a model may write a
// note while it chats, but no one is obliged to. This pass runs on the web
// server's own clock, reads the conversations since the last pass, and updates
// MEMORY.md and USER.md with a cheap model that has no other tool.

const (
	// reviewEvery is how often a pass may read the history: often enough that
	// the notes keep up with the week, rarely enough to cost almost nothing.
	reviewEvery = 20 * time.Hour
	// reviewWindow is the longest stretch a pass looks back on when it has never
	// run before, so a first pass does not try to read a year of conversations.
	reviewWindow = 7 * 24 * time.Hour
	// reviewSessions and reviewChars bound what one pass reads, and so what it costs.
	reviewSessions = 8
	reviewChars    = 12000
)

// memoryReviewer runs the consolidation pass against the notes the runtime
// keeps. It is safe to call from several places at once: only one pass runs.
type memoryReviewer struct {
	rt       *app.Runtime
	backends *chat.Backends
	routine  func() string // the profile routine work runs on (a cheap one); nil is the chat's own
	logf     func(string, ...any)
	now      func() time.Time
	// styleOn says whether the owner has allowed reading the Sent folder to describe how they write; nil is no.
	styleOn func() bool

	mu         sync.Mutex
	running    bool
	styleTried time.Time // the last scheduled attempt, so a mailbox that fails is not tried every hour
}

func newMemoryReviewer(rt *app.Runtime, backends *chat.Backends, routine func() string, logf func(string, ...any)) *memoryReviewer {
	return &memoryReviewer{rt: rt, backends: backends, routine: routine, logf: logf, now: time.Now}
}

// Run reviews the conversations since the last pass. A scheduled call does
// nothing when a pass already read the history recently; force is the person
// asking for one now. It returns what it did, or why it could not.
func (r *memoryReviewer) Run(ctx context.Context, force bool) (memory.Consolidation, error) {
	notes := r.rt.Notes()
	sessions := r.rt.Sessions()
	if sessions == nil {
		return memory.Consolidation{}, errors.New("the conversation history is not available here, so there is nothing to learn from")
	}
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return memory.Consolidation{}, errors.New("a review is already running")
	}
	r.running = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	now := r.now()
	// The repair needs no model, so it goes first and always: duplicates and stale guesses are let go even when the
	// history is not read, or there is no model to read it with.
	letGo := 0
	if rep, err := notes.Repair(now); err != nil {
		if r.logf != nil {
			r.logf("memory: repair: %v", err)
		}
	} else {
		letGo = rep.Total()
	}
	r.refreshStyle(ctx, now)
	since := notes.Reviewed()
	if since.IsZero() {
		since = now.Add(-reviewWindow)
	}
	if !force && now.Sub(since) < reviewEvery {
		return memory.Consolidation{LetGo: letGo, Since: since, Until: now}, nil
	}
	be, err := r.backend()
	if err != nil {
		return memory.Consolidation{LetGo: letGo}, err
	}
	conversations, err := sessions.Since(since, reviewSessions, reviewChars)
	if err != nil {
		return memory.Consolidation{}, err
	}
	res := memory.Consolidation{Sessions: len(conversations), LetGo: letGo, Since: since, Until: now}
	if len(conversations) == 0 {
		if err := notes.MarkReviewed(now); err != nil {
			return res, err
		}
		return res, nil
	}

	before := notes.Snapshot()
	// A note about the person must quote what they typed in these conversations: the "user" lines of a job or
	// a watch are prompts and what a service returned, so they are not read as the person's words.
	said := func() []string { m, _ := sessions.PersonSaidSince(since); return m }
	label := provider.Label{Source: "memory", Background: true}
	if err := runReview(ctx, be, notes, said, conversations, r.rt.GateModel(), label); err != nil {
		return res, err
	}
	if err := notes.MarkReviewed(now); err != nil {
		return res, err
	}
	res.Added, res.Changed, res.Removed = memory.Diff(before, notes.Snapshot())
	if r.logf != nil {
		r.logf("memory: %s", res.Summary())
	}
	return res, nil
}

// backend picks the model a review runs on: the cheap one routine work uses
// when that is set up, and the chat's own otherwise. A review that fails on the
// cheap model is not retried on an expensive one unasked.
func (r *memoryReviewer) backend() (chat.Backend, error) {
	if r.backends == nil || r.backends.Open == nil {
		return chat.Backend{}, errors.New("no model is set up to review the notes")
	}
	if name := r.profile(); name != "" && slices.Contains(r.backends.Names, name) {
		if be, err := r.backends.Open(name); err == nil {
			return be, nil
		}
	}
	be, err := r.backends.Open(r.backends.Default)
	if err != nil {
		return chat.Backend{}, err
	}
	return be, nil
}

func (r *memoryReviewer) profile() string {
	if r.routine == nil {
		return ""
	}
	return r.routine()
}

// refreshStyle learns the writing style from the Sent folder when the owner has allowed it and the description is
// missing or old. It is the schedule's own; asking in Settings or with `tal email style learn` goes to LearnStyle.
func (r *memoryReviewer) refreshStyle(ctx context.Context, now time.Time) {
	if r.styleOn == nil || !r.styleOn() || r.rt.Mail() == nil || !styleDue(r.rt.Notes(), now) || now.Sub(r.styleTried) < styleRetryEvery {
		return
	}
	r.styleTried = now
	if _, n, err := r.LearnStyle(ctx); err != nil {
		if r.logf != nil {
			r.logf("style: %v", err)
		}
	} else if r.logf != nil {
		r.logf("style: learned how you write from %d sent messages", n)
	}
}

// LearnStyle reads the Sent folder now and keeps a description of how the person writes, on the model routine work uses.
func (r *memoryReviewer) LearnStyle(ctx context.Context) (string, int, error) {
	var src sentSource // a nil mailbox is no source: a typed nil inside the interface would not read as one
	if m := r.rt.Mail(); m != nil {
		src = m
	}
	if src == nil {
		return "", 0, errors.New("no mailbox is set up to learn from")
	}
	be, err := r.backend()
	if err != nil {
		return "", 0, err
	}
	return learnStyle(ctx, src, r.rt.Notes(), be.Provider, be.Model, r.rt.GateModel())
}

// runReview is the review itself: a model that has only the notes as a tool reads the conversations and edits them. It
// is what the schedule, the Settings button and `tal memory eval` all run, so a change to it is tested by all three.
// said returns what the person typed, which a note about them must quote; gate is the spending limit, and label says
// whose work the model calls count as.
func runReview(ctx context.Context, be chat.Backend, notes *memory.Notes, said func() []string, conversations []memory.SessionText, gate func(context.Context) error, label provider.Label) error {
	reg := tool.NewRegistry()
	// The reviewer's only tool is the notes themselves: it cannot run a command, read a file, or start anything, so
	// the worst a confused pass can do is write a bad note, which the person sees and can undo.
	memory.RegisterTools(reg, notes, nil, "consolidation", "", said)
	a := &agent.Agent{
		Provider: be.Provider,
		Model:    be.Model,
		Tools:    reg,
		System:   memory.ReviewSystem(notes.Prompt()),
		MaxSteps: 12,
		Approve:  func(string, string) bool { return false },
		// The review is still work the person pays for, and the same limits hold it back as any other.
		BeforeModel: gate,
	}
	_, err := a.Run(provider.WithLabel(ctx, label), memory.ReviewPrompt(conversations))
	return err
}
