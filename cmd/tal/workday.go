package main

import (
	"sync"
	"time"

	"talaria/internal/cron"
	"talaria/internal/persona"
	"talaria/internal/project"
)

// workday starts projects' staff on their day: at the start of each one's working hours a session to plan it, and at
// the end a session to report on it. It is asked at each look of the web service's scheduler, and does its work at
// most once a minute: there is no schedule per staff member to keep in step, so changing hours applies at once.
type workday struct {
	projects *project.Store
	agents   *persona.Store
	jobs     *cron.Store
	// open says a project may start work now: active and not past its budget.
	open func(p project.Project) bool
	logf func(string, ...any)

	mu   sync.Mutex
	last time.Time
}

const (
	planStagger = 3 * time.Minute  // staff plan a few minutes apart, so a team does not start at once
	planCutoff  = 30 * time.Minute // a plan is not started in the last half hour of the day
	reportLate  = 4 * time.Hour    // a report not started within this of the day's end is skipped
)

func (w *workday) tick(ctl cron.Control, now time.Time) {
	if w == nil || w.projects == nil || w.agents == nil {
		return
	}
	w.mu.Lock()
	if now.Sub(w.last) < time.Minute {
		w.mu.Unlock()
		return
	}
	w.last = now
	w.mu.Unlock()
	list, err := w.projects.List()
	if err != nil {
		return
	}
	for _, p := range list {
		if p.Status != project.Active || (w.open != nil && !w.open(p)) {
			continue
		}
		for i, a := range w.agents.Team(p.ID) {
			if a.Paused {
				continue
			}
			w.step(ctl, p, a, i, now)
		}
	}
}

func (w *workday) step(ctl cron.Control, p project.Project, a persona.Agent, i int, now time.Time) {
	start, end, working := p.HoursOf(a).Day(now)
	if !working {
		return
	}
	day := project.DayOf(now)
	plan, planned, err := w.projects.PlanOf(p.ID, a.ID, day)
	if err != nil {
		return
	}
	switch {
	case !planned && !now.Before(start.Add(time.Duration(i)*planStagger)) && now.Before(end.Add(-planCutoff)):
		w.start(ctl, p, a, project.SessionPlan, a.Name+": plan the day", func() (bool, error) { return w.projects.StartPlan(p.ID, a.ID, day) })
	case planned && plan.Status == project.PlanApproved && !plan.Reported && !now.Before(end) && now.Before(end.Add(reportLate)):
		w.start(ctl, p, a, project.SessionReport, a.Name+": report on the day", func() (bool, error) { return w.projects.MarkReported(p.ID, a.ID, day) })
	}
}

// start starts a session if the project has room for a task, and marks it begun only then: a project that is busy
// tries again at the next look.
func (w *workday) start(ctl cron.Control, p project.Project, a persona.Agent, session, name string, mark func() (bool, error)) {
	job := cron.Job{Name: name, Prompt: "(written when it runs)", Gateway: project.Gateway, ChatID: p.ChatID, Agent: a.Name, Session: session, TimeoutSec: 15 * 60}
	if busy(ctl, p) {
		return
	}
	ok, err := mark()
	if err != nil || !ok {
		return
	}
	if _, err := cron.StartTask(w.jobs, ctl, job); err != nil && w.logf != nil {
		w.logf("project %s: %s could not start: %v", p.ID, name, err)
	}
}

// busy says the project has as many tasks running as it allows.
func busy(ctl cron.Control, p project.Project) bool {
	if ctl == nil {
		return false
	}
	n := 0
	for _, r := range ctl.Runs(project.Gateway, p.ChatID) {
		if r.Kind == cron.KindTask {
			n++
		}
	}
	return n >= p.Running
}
