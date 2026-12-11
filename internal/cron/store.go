package cron

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"talaria/internal/filelock"
)

const (
	maxJobs   = 50
	maxPrompt = 4000
)

// Job kinds.
const (
	KindTask  = "task"
	KindGoal  = "goal"
	KindWatch = "watch"
)

// DefaultGateway is the gateway a job belongs to when none is named, which is
// every job written before there was more than one.
const DefaultGateway = "telegram"

// Job is one scheduled agent task.
type Job struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Prompt   string `json:"prompt"`
	// Gateway names the chat service the result is delivered through, and ChatID
	// the chat on it. A chat is only ever one service's, so a Telegram user ID
	// and a Discord one can never be mistaken for each other.
	Gateway    string `json:"gateway,omitempty"`
	ChatID     int64  `json:"chat_id"`
	AllowRisky bool   `json:"allow_risky"` // may run tools that normally need approval
	// Kind says what the job is for: "" is a scheduled prompt, KindTask a
	// background task the user started from a chat, KindGoal a check-in on a goal.
	Kind string `json:"kind,omitempty"`
	// Goal is the goal a KindGoal job checks in on; its prompt is written fresh
	// from the goal's state at each run.
	Goal string `json:"goal,omitempty"`
	// Watch is the watch a KindWatch job polls.
	Watch string `json:"watch,omitempty"`
	// Recipe is the ready-made recipe a scheduled prompt was added from, so the app can show it as added and take it away.
	Recipe string `json:"recipe,omitempty"`
	// Routine is the saved routine (see package routine) this job repeats: the steps are read when it runs, and it may
	// use the browser without asking, though never to delete or post.
	Routine string `json:"routine,omitempty"`
	// Parent is the run (see package runlog) this task follows up, when the user wrote to a finished task to carry it on.
	Parent string `json:"parent,omitempty"`
	// Agent is the saved agent (see package persona) that does a task: its instructions are added, its model is used
	// unless the job names one, and a look-only agent gets no tool that needs approval. "main" or "" is Talaria's own.
	Agent string `json:"agent,omitempty"`
	// Card is the kanban card (see package kanban) this task works on; the card follows the task.
	Card string `json:"card,omitempty"`
	// Session is a project staff member's plan, report, approved-action or chat session ("plan", "report", "action", "chat"; see package project): its prompt
	// is written when it runs, from the project as it stands then. "action" carries out one call the person allowed
	// (Action, by ID), as it was kept, without asking a model.
	Session string `json:"session,omitempty"`
	Action  int64  `json:"action,omitempty"`
	// Untrusted says the prompt carries something an outside party wrote (a webhook's payload): the run starts as one
	// that has already read outside content, so anything that could send something out is refused.
	Untrusted bool `json:"untrusted,omitempty"`
	// RecipeValues is what the user filled in for it (a topic), so the app can show it again when the recipe is changed.
	RecipeValues map[string]string `json:"recipe_values,omitempty"`
	// TimeoutSec overrides how long one run may take; 0 means the scheduler's own limit.
	TimeoutSec int `json:"timeout_sec,omitempty"`
	// Profile and Environment say which model profile the job runs on and where
	// its shell and file tools run. "" means the gateway's default at the time of
	// each run, which is how a job created on the default behaves.
	Profile     string    `json:"profile,omitempty"`
	Environment string    `json:"environment,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	NextRun     time.Time `json:"next_run"`
	LastRun     time.Time `json:"last_run,omitzero"`
	LastStatus  string    `json:"last_status,omitempty"`
	// ClaimedAt and LeaseUntil mark a run in progress: while the lease lives
	// the job is not handed out again; if the process dies, the lease lapses
	// and the job is handed out once more. Attempts counts claims since the
	// last success; a one-shot job that fails MaxAttempts times is dropped.
	ClaimedAt  time.Time `json:"claimed_at,omitzero"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Attempts   int       `json:"attempts,omitempty"`
}

// MaxAttempts is how many times a one-shot job is tried before it is dropped.
const MaxAttempts = 3

// claimLease is how long a claim lasts: the job's own run limit (or the
// scheduler's default), plus grace for delivery and recording the outcome.
func claimLease(j Job) time.Duration {
	run := 10 * time.Minute
	if j.TimeoutSec > 0 {
		run = min(time.Duration(j.TimeoutSec)*time.Second, 2*time.Hour)
	}
	return run + 5*time.Minute
}

// retryBackoff is how long a failed one-shot waits before its next attempt.
func retryBackoff(attempts int) time.Duration {
	d := time.Minute << max(0, attempts-1)
	return min(d, 15*time.Minute)
}

// Store keeps jobs in one JSON file. It rereads the file on every call, so
// edits made by another process are picked up on the next scheduler tick.
type Store struct {
	Path string
	Now  func() time.Time // defaults to time.Now; tests override

	mu sync.Mutex
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// lockFile takes the inter-process lock for the jobs file, so the CLI and the
// gateway cannot read, change and save it in between each other. Callers hold
// s.mu first and release in the reverse order. Reads need no lock: saves are
// atomic renames, so a read never sees half a file.
func (s *Store) lockFile() (func(), error) {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return nil, err
	}
	return filelock.Lock(s.Path)
}

func (s *Store) load() ([]Job, error) {
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var f struct {
		Jobs []Job `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s is corrupt (fix or delete it): %w", s.Path, err)
	}
	for i := range f.Jobs {
		if f.Jobs[i].Gateway == "" {
			f.Jobs[i].Gateway = DefaultGateway
		}
	}
	return f.Jobs, nil
}

// save writes via a temp file and rename so a crash never leaves half a file.
func (s *Store) save(jobs []Job) error {
	raw, err := json.MarshalIndent(struct {
		Jobs []Job `json:"jobs"`
	}{jobs}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "jobs-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil { // Close before Chmod/Rename for portability
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil { // prompts may be private
		return err
	}
	return os.Rename(tmp.Name(), s.Path)
}

func (s *Store) List() ([]Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs, err := s.load()
	slices.SortFunc(jobs, func(a, b Job) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return jobs, err
}

// checkAdd normalises and validates a job for Add, assigning everything but
// its ID. It touches no state, so callers can fail before taking any lock.
func checkAdd(j Job, now time.Time) (Job, error) {
	j.Schedule = strings.Join(strings.Fields(j.Schedule), " ")
	j.Prompt = strings.TrimSpace(j.Prompt)
	if j.Gateway == "" {
		j.Gateway = DefaultGateway
	}
	switch {
	case j.Prompt == "":
		return Job{}, errors.New("prompt is empty")
	case len(j.Prompt) > maxPrompt:
		return Job{}, fmt.Errorf("prompt too long (%d bytes, max %d)", len(j.Prompt), maxPrompt)
	case j.ChatID == 0:
		return Job{}, errors.New("job has no delivery chat")
	case !plainName(j.Profile) || !plainName(j.Environment) || !plainName(j.Gateway) || !plainName(j.Goal) || !plainName(j.Recipe) || !plainName(j.Parent) || !plainName(j.Routine):
		return Job{}, errors.New("gateway, profile, environment and goal must be short plain names")
	case j.Kind != "" && j.Kind != KindTask && j.Kind != KindGoal && j.Kind != KindWatch:
		return Job{}, fmt.Errorf("unknown job kind %q", j.Kind)
	case j.Kind == KindGoal && j.Goal == "":
		return Job{}, errors.New("a goal job needs a goal")
	case j.Kind == KindWatch && j.Watch == "":
		return Job{}, errors.New("a watch job needs a watch")
	case j.TimeoutSec < 0:
		return Job{}, errors.New("timeout must not be negative")
	}
	sch, err := ParseSchedule(j.Schedule)
	if err != nil {
		return Job{}, err
	}
	next, ok := sch.Next(now)
	if !ok {
		return Job{}, fmt.Errorf("schedule %q never fires (a time in the past, or a date that does not exist)", j.Schedule)
	}
	if j.Name = strings.Join(strings.Fields(j.Name), " "); j.Name == "" {
		j.Name = snippet(j.Prompt, 40)
	}
	j.CreatedAt, j.NextRun = now, next
	return j, nil
}

// insertLocked assigns an ID and saves the job; the caller holds both locks
// and a fresh load, so the cap and the ID check see every job.
func (s *Store) insertLocked(jobs []Job, j Job) (Job, error) {
	if len(jobs) >= maxJobs {
		return Job{}, fmt.Errorf("too many jobs (max %d): remove one first", maxJobs)
	}
	j.ID = newID(jobs)
	return j, s.save(append(jobs, j))
}

// Add validates and stores a job, assigning its ID and first run time.
func (s *Store) Add(j Job) (Job, error) {
	j, err := checkAdd(j, s.now())
	if err != nil {
		return Job{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return Job{}, err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return Job{}, err
	}
	return s.insertLocked(jobs, j)
}

// checkAddNow normalises and validates a job for AddNow, assigning everything
// but its ID. It touches no state, so callers can fail before taking any lock.
func checkAddNow(j Job, now time.Time) (Job, error) {
	j.Schedule = "@at " + now.UTC().Format(time.RFC3339)
	j.Prompt = strings.TrimSpace(j.Prompt)
	switch {
	case j.Prompt == "":
		return Job{}, errors.New("prompt is empty")
	case len(j.Prompt) > maxPrompt:
		return Job{}, fmt.Errorf("prompt too long (%d bytes, max %d)", len(j.Prompt), maxPrompt)
	case j.ChatID == 0:
		return Job{}, errors.New("job has no delivery chat")
	case !plainName(j.Profile) || !plainName(j.Environment) || !plainName(j.Gateway) || !plainName(j.Routine) || !plainName(j.Parent):
		return Job{}, errors.New("gateway, profile, environment and routine must be short plain names")
	case j.Session != "" && j.Session != "plan" && j.Session != "report" && j.Session != "action" && j.Session != "chat":
		return Job{}, fmt.Errorf("unknown session %q", j.Session)
	case j.TimeoutSec < 0:
		return Job{}, errors.New("timeout must not be negative")
	}
	if j.Gateway == "" {
		j.Gateway = DefaultGateway
	}
	if j.Name = strings.Join(strings.Fields(j.Name), " "); j.Name == "" {
		j.Name = snippet(j.Prompt, 40)
	}
	j.CreatedAt, j.NextRun = now, now
	return j, nil
}

// AddNow stores a job to run as soon as the scheduler next looks, once. It is
// how a background task starts: the scheduler claims it, runs it and delivers
// its result like any other job.
func (s *Store) AddNow(j Job) (Job, error) {
	j, err := checkAddNow(j, s.now())
	if err != nil {
		return Job{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return Job{}, err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return Job{}, err
	}
	return s.insertLocked(jobs, j)
}

// AddTask stores a background task if the chat has room for one: running tasks
// (counted by the caller from the scheduler, which the store cannot see) plus
// stored ones must leave a free slot under max. Stored tasks the caller
// already counted are not counted twice. The count and the insert happen under
// one lock, so two calls at once cannot both pass.
func (s *Store) AddTask(j Job, running map[string]bool, max int) (Job, error) {
	j, err := checkAddNow(j, s.now())
	if err != nil {
		return Job{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return Job{}, err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return Job{}, err
	}
	n := len(running)
	for _, sj := range jobs {
		if sj.Kind == KindTask && sj.ChatID == j.ChatID && sj.Gateway == j.Gateway && !running[sj.ID] {
			n++
		}
	}
	if n >= max {
		return Job{}, tooManyTasks(fmt.Sprintf("this chat already has %d background tasks going (the most is %d): wait for one to finish or cancel one with task_cancel", n, max))
	}
	return s.insertLocked(jobs, j)
}

// GoalCheckinTimeout is how long one check-in on a goal may work.
const GoalCheckinTimeout = 30 * time.Minute

// ScheduleGoal makes the goal's check-ins happen every interval, replacing any
// schedule it had. It is safe to call again: a goal has at most one. The
// removal and the new schedule happen under one lock, so a crash or a
// concurrent call cannot leave none or two.
func (s *Store) ScheduleGoal(goalID, gateway string, chatID int64, name string, every time.Duration, allowRisky bool, profile, environment string) error {
	if every < MinInterval {
		return fmt.Errorf("check-ins must be at least %s apart", MinInterval)
	}
	j, err := checkAdd(Job{
		Name: name, Kind: KindGoal, Goal: goalID, Gateway: gateway, ChatID: chatID, AllowRisky: allowRisky,
		Profile: profile, Environment: environment,
		Schedule: "@every " + every.String(), Prompt: "check in on goal " + goalID,
		TimeoutSec: int(GoalCheckinTimeout / time.Second),
	}, s.now())
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	keep := jobs[:0]
	for _, sj := range jobs {
		if !(sj.Kind == KindGoal && sj.Goal == goalID) {
			keep = append(keep, sj)
		}
	}
	_, err = s.insertLocked(keep, j)
	return err
}

// UnscheduleGoal stops a goal's check-ins.
func (s *Store) UnscheduleGoal(goalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	keep := jobs[:0]
	for _, j := range jobs {
		if !(j.Kind == KindGoal && j.Goal == goalID) {
			keep = append(keep, j)
		}
	}
	if len(keep) == len(jobs) {
		return nil
	}
	return s.save(keep)
}

// WatchPollTimeout is how long one poll of a watch, and the look at what changed, may take.
const WatchPollTimeout = 10 * time.Minute

// MinWatchInterval is the shortest time between polls.
const MinWatchInterval = 5 * time.Minute

// ScheduleWatch makes a watch poll every interval, replacing any schedule it
// had. The removal and the new schedule happen under one lock, so a crash or
// a concurrent call cannot leave none or two.
func (s *Store) ScheduleWatch(watchID, gateway string, chatID int64, name string, every time.Duration) error {
	if every < MinWatchInterval {
		return fmt.Errorf("a watch polls at most every %s", MinWatchInterval)
	}
	j, err := checkAdd(Job{
		Name: name, Kind: KindWatch, Watch: watchID, Gateway: gateway, ChatID: chatID,
		Schedule: "@every " + every.String(), Prompt: "poll watch " + watchID, TimeoutSec: int(WatchPollTimeout / time.Second),
	}, s.now())
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	keep := jobs[:0]
	for _, sj := range jobs {
		if !(sj.Kind == KindWatch && sj.Watch == watchID) {
			keep = append(keep, sj)
		}
	}
	_, err = s.insertLocked(keep, j)
	return err
}

// UnscheduleWatch stops a watch's polling.
func (s *Store) UnscheduleWatch(watchID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	keep := jobs[:0]
	for _, j := range jobs {
		if !(j.Kind == KindWatch && j.Watch == watchID) {
			keep = append(keep, j)
		}
	}
	if len(keep) == len(jobs) {
		return nil
	}
	return s.save(keep)
}

// NextPoll says when a watch will next be polled, if it is scheduled.
func (s *Store) NextPoll(watchID string) (time.Time, bool) {
	jobs, err := s.List()
	if err != nil {
		return time.Time{}, false
	}
	for _, j := range jobs {
		if j.Kind == KindWatch && j.Watch == watchID {
			return j.NextRun, true
		}
	}
	return time.Time{}, false
}

// SetGoalNext makes a goal's next check-in happen at that time, once: the schedule goes on from there as it was.
// A check-in that is running when this is called keeps its place; the new time is what the schedule then waits for.
func (s *Store) SetGoalNext(goalID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	for i := range jobs {
		if jobs[i].Kind == KindGoal && jobs[i].Goal == goalID {
			jobs[i].NextRun = at
			return s.save(jobs)
		}
	}
	return errors.New("that goal has no check-ins scheduled")
}

// WakeGoal brings a goal's next check-in forward to now, because something it is waiting for has happened. It never
// brings it nearer than minGap after the last check-in began or, if one is running, after now, so a restless
// watch cannot make a goal run again and again. It returns when the check-in will happen.
func (s *Store) WakeGoal(goalID string, minGap time.Duration) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return time.Time{}, err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return time.Time{}, err
	}
	now := s.now()
	for i := range jobs {
		j := &jobs[i]
		if j.Kind != KindGoal || j.Goal != goalID {
			continue
		}
		at := now
		if !j.ClaimedAt.IsZero() {
			at = now.Add(minGap)
		} else if !j.LastRun.IsZero() && j.LastRun.Add(minGap).After(at) {
			at = j.LastRun.Add(minGap)
		}
		if j.NextRun.Before(at) {
			return j.NextRun, nil // it is due sooner than that already
		}
		j.NextRun = at
		return at, s.save(jobs)
	}
	return time.Time{}, errors.New("that goal has no check-ins scheduled")
}

// NextCheckin says when a goal's next check-in is due, if it has one.
func (s *Store) NextCheckin(goalID string) (time.Time, bool) {
	jobs, err := s.List()
	if err != nil {
		return time.Time{}, false
	}
	for _, j := range jobs {
		if j.Kind == KindGoal && j.Goal == goalID {
			return j.NextRun, true
		}
	}
	return time.Time{}, false
}

// Remove deletes a job. If chatID is non-zero, only jobs of that chat on that
// gateway can be removed.
func (s *Store) Remove(id, gateway string, chatID int64) error {
	if gateway == "" {
		gateway = DefaultGateway
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	for i, j := range jobs {
		if j.ID == id && (chatID == 0 || (j.ChatID == chatID && j.Gateway == gateway)) {
			return s.save(append(jobs[:i], jobs[i+1:]...))
		}
	}
	return fmt.Errorf("no job with id %q", id)
}

// ClaimDue hands out the jobs due at now under a lease (see Job.ClaimedAt):
// each claimed job stays stored, marked claimed until its lease lapses, and
// recurring jobs move to their next future run in the same write (so downtime
// causes at most one catch-up run). A claimed job is never handed out twice
// while its lease lives; if the process dies before Finish or Release, the
// lease lapses and the job is handed out again — at-least-once, not lost.
//
// With a gateway named, only that gateway's jobs are claimed; the others are
// left exactly as they are for whoever serves them, so a job for a service that
// is not running waits for it rather than being claimed and lost.
func (s *Store) ClaimDue(now time.Time, gateway string) ([]Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return nil, err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil || len(jobs) == 0 {
		return nil, err
	}

	var due []Job
	keep := jobs[:0]
	changed := false
	for _, j := range jobs {
		if gateway != "" && j.Gateway != gateway {
			keep = append(keep, j)
			continue
		}
		if !j.ClaimedAt.IsZero() {
			if j.LeaseUntil.After(now) {
				keep = append(keep, j) // a run is in progress under a live lease
				continue
			}
			// The lease lapsed without a finish: the process died mid-run.
			// Make the job due again below, as if never claimed.
			j.ClaimedAt, j.LeaseUntil = time.Time{}, time.Time{}
			j.NextRun = now
			changed = true
		}
		if j.NextRun.After(now) {
			keep = append(keep, j)
			continue
		}
		changed = true
		sch, err := ParseSchedule(j.Schedule)
		if err != nil { // hand-edited into nonsense: park it instead of losing it
			j.LastStatus = "invalid schedule: " + err.Error()
			j.NextRun = now.AddDate(100, 0, 0)
			j.ClaimedAt, j.LeaseUntil = time.Time{}, time.Time{}
			keep = append(keep, j)
			continue
		}
		j.ClaimedAt, j.LeaseUntil = now, now.Add(claimLease(j))
		j.Attempts++
		due = append(due, j)
		if next, ok := sch.Next(now); ok {
			j.NextRun = next
		} else {
			j.NextRun = j.LeaseUntil // a one-shot waits out its lease, no sooner
		}
		keep = append(keep, j)
	}
	if !changed {
		return nil, nil
	}
	return due, s.save(keep)
}

// Finish records the outcome of a run and ends its claim. A one-shot job is
// then gone — unless it failed, in which case it waits out a backoff and is
// tried again, up to MaxAttempts, so one bad minute does not lose it. A
// recurring job stays, its attempt count reset by anything but a failure.
func (s *Store) Finish(id string, at time.Time, status string) error {
	return s.finish(id, at, status, false)
}

// FinishFinal records the outcome of a run that must not be tried again even though it failed: it had already
// acted, so a second attempt could do the same thing twice. A one-shot job is then gone, as after a success.
func (s *Store) FinishFinal(id string, at time.Time, status string) error {
	return s.finish(id, at, status, true)
}

// wouldRetry says whether a failure of this job would normally be tried again: it is a one-shot with attempts left.
func (s *Store) wouldRetry(j Job) bool {
	sch, err := ParseSchedule(j.Schedule)
	if err != nil {
		return false
	}
	_, recurring := sch.Next(s.now())
	return !recurring && j.Attempts < MaxAttempts
}

func (s *Store) finish(id string, at time.Time, status string, final bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	for i := range jobs {
		if jobs[i].ID != id {
			continue
		}
		j := &jobs[i]
		j.LastRun, j.LastStatus = at, status
		j.ClaimedAt, j.LeaseUntil = time.Time{}, time.Time{}
		sch, serr := ParseSchedule(j.Schedule)
		recurring := true // an unparseable job was parked, never a one-shot to drop
		if serr == nil {
			_, recurring = sch.Next(at)
		}
		failed := strings.HasPrefix(status, "error")
		switch {
		case !recurring && failed && !final && j.Attempts < MaxAttempts:
			j.NextRun = at.Add(retryBackoff(j.Attempts))
			return s.save(jobs)
		case !recurring:
			if j.Kind == KindTask {
				s.recordDone(*j, status, at) // kept so the user can run it again
			}
			return s.save(append(jobs[:i], jobs[i+1:]...))
		case !failed:
			j.Attempts = 0
		}
		return s.save(jobs)
	}
	return nil // the job was removed while it ran
}

// Release ends a claim without recording an outcome: the run never really
// happened (the process is shutting down, or the job never got a slot), so
// the job is due again at once and no attempt is counted against it.
func (s *Store) Release(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	jobs, err := s.load()
	if err != nil {
		return err
	}
	for i := range jobs {
		if jobs[i].ID == id && !jobs[i].ClaimedAt.IsZero() {
			jobs[i].ClaimedAt, jobs[i].LeaseUntil = time.Time{}, time.Time{}
			if jobs[i].Attempts > 0 {
				jobs[i].Attempts--
			}
			if sch, err := ParseSchedule(jobs[i].Schedule); err == nil {
				if _, ok := sch.Next(s.now()); !ok {
					jobs[i].NextRun = s.now() // a one-shot is due again at once
				}
			}
			return s.save(jobs)
		}
	}
	return nil
}

// Exists reports whether a job with the ID is stored, claimed or not.
// An unreadable file reads as absent.
func (s *Store) Exists(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs, err := s.load()
	if err != nil {
		return false
	}
	for _, j := range jobs {
		if j.ID == id {
			return true
		}
	}
	return false
}

func newID(existing []Job) string {
	for {
		var b [4]byte
		rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		taken := false
		for _, j := range existing {
			taken = taken || j.ID == id
		}
		if !taken {
			return id
		}
	}
}

func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// plainName accepts an empty name, or a short one without control characters.
func plainName(s string) bool {
	if len(s) > 100 {
		return false
	}
	for _, r := range s {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}
