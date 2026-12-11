package main

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"talaria/internal/cron"
	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/project"
)

// workday starts projects' staff on their day: at the start of each one's working hours a session to plan it, and at
// the end a session to report on it. It is asked at each look of the web service's scheduler, and does its work at
// most once a minute: there is no schedule per staff member to keep in step, so changing hours applies at once.
type workday struct {
	ctl      cron.Control // the scheduler it was last given, for poke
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
	w.ctl = ctl
	w.mu.Unlock()
	list, err := w.projects.List()
	if err != nil {
		return
	}
	w.actions(ctl, list, now)
	w.chats(ctl, list)
	for _, p := range list {
		if p.Status != project.Active || (w.open != nil && !w.open(p)) {
			continue
		}
		team := w.agents.Team(p.ID)
		// A lead plans first, and the others wait for its plan (for half an hour at most), so its suggestions are on
		// the board when they plan.
		wait := false
		if i := slices.IndexFunc(team, func(a persona.Agent) bool { return a.ID == p.Lead }); i >= 0 {
			lead := team[i]
			team = append(append([]persona.Agent{lead}, team[:i]...), team[i+1:]...)
			start, _, working := p.HoursOf(lead).Day(now)
			plan, planned, _ := w.projects.PlanOf(p.ID, lead.ID, project.DayOf(now))
			wait = !lead.Paused && working && now.Before(start.Add(planCutoff)) && (!planned || plan.Status == project.PlanDrafting)
		}
		for i, a := range team {
			if a.Paused || wait && a.ID != p.Lead {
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

// projectLines writes the digest's line for each project that did something in the window or waits for the person:
// "Acme: 3 cards finished, Mia’s plan waits for you, 1 question for you, $1.20 spent today".
func projectLines(projects *project.Store, agents *persona.Store, cards *kanban.Store, spent func(id string) float64) func(since, until time.Time) []string {
	return func(since, until time.Time) []string {
		if projects == nil {
			return nil
		}
		list, err := projects.List()
		if err != nil {
			return nil
		}
		day := project.DayOf(until)
		var out []string
		for _, p := range list {
			if p.Status == project.Archived {
				continue
			}
			var parts []string
			if cards != nil {
				finished, failed := 0, 0
				cs, _ := cards.List(project.Gateway, p.ChatID)
				for _, c := range cs {
					if c.Finished.Before(since) || c.Finished.After(until) {
						continue
					}
					if c.Status != "" {
						failed++
					} else {
						finished++
					}
				}
				if finished > 0 {
					parts = append(parts, plural(finished, "card finished", "cards finished"))
				}
				if failed > 0 {
					parts = append(parts, plural(failed, "card did not finish", "cards did not finish"))
				}
			}
			if agents != nil {
				plans, _ := projects.Plans(p.ID, day)
				for _, pl := range plans {
					if pl.Status != project.PlanWaiting {
						continue
					}
					if a, ok := agents.Get(pl.Agent); ok {
						parts = append(parts, a.Name+"’s plan waits for you")
					}
				}
			}
			if q, _ := projects.Questions(p.ID); len(q) > 0 {
				parts = append(parts, plural(len(q), "question for you", "questions for you"))
			}
			if len(parts) == 0 {
				continue
			}
			if spent != nil {
				if d := spent(p.ID); d > 0 {
					parts = append(parts, fmt.Sprintf("$%.2f spent today", d))
				}
			}
			out = append(out, p.Name+": "+strings.Join(parts, ", "))
		}
		return out
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// poke looks again now, for something the person just allowed.
func (w *workday) poke() {
	if w == nil {
		return
	}
	w.mu.Lock()
	ctl := w.ctl
	w.last = time.Time{}
	w.mu.Unlock()
	if ctl != nil {
		w.tick(ctl, time.Now())
	}
}

// actions starts the requests the person allowed, each as soon as its project has room for a task, whatever the hour:
// the person said yes to it. Requests that waited a week are let go, and their staff told.
func (w *workday) actions(ctl cron.Control, list []project.Project, now time.Time) {
	if expired, _ := w.projects.Expire(now); len(expired) > 0 {
		for _, a := range expired {
			w.projects.Log(a.Project, a.Agent, a.Who, project.EntryAction, "Not answered within a week, so it was let go: "+a.Describe())
			w.projects.Instruct(a.Project, []string{a.Agent}, false, "Your request was not answered within a week, so it will not be done: "+a.Describe())
		}
	}
	allowed, err := w.projects.Allowed()
	if err != nil || len(allowed) == 0 {
		return
	}
	byID := map[string]project.Project{}
	for _, p := range list {
		byID[p.ID] = p
	}
	for _, act := range allowed {
		p, ok := byID[act.Project]
		a, found := w.agents.Get(act.Agent)
		if !ok || p.Status == project.Archived || !found {
			w.projects.Settle(act.Project, act.ID, project.ActionAllowed, project.ActionFailed, "not run: the project or the staff member who asked is gone")
			continue
		}
		if p.Status != project.Active || (w.open != nil && !w.open(p)) || busy(ctl, p) {
			continue // a paused project, or one past its limit, carries it out once it opens again
		}
		job := cron.Job{Name: a.Name + ": " + act.Tool + " (approved)", Prompt: "(an approved request)", Gateway: project.Gateway, ChatID: p.ChatID, Agent: a.Name,
			Session: project.SessionAction, Action: act.ID, TimeoutSec: 10 * 60}
		if ok, _ := w.projects.Settle(act.Project, act.ID, project.ActionAllowed, project.ActionRunning, ""); !ok {
			continue // started already
		}
		if _, err := cron.StartTask(w.jobs, ctl, job); err != nil {
			w.projects.Settle(act.Project, act.ID, project.ActionRunning, project.ActionAllowed, "")
			if w.logf != nil {
				w.logf("project %s: an approved request could not start: %v", p.ID, err)
			}
		}
	}
}

// chats starts the answers owed in projects' chats, each as soon as its project has room, whatever the hour: the person
// is waiting for it. A project that is paused or past its budget keeps them owed until it opens again; one owed by a
// staff member who has gone or been paused is let go.
func (w *workday) chats(ctl cron.Control, list []project.Project) {
	waits, err := w.projects.ChatWaits("")
	if err != nil || len(waits) == 0 {
		return
	}
	byID := map[string]project.Project{}
	for _, p := range list {
		byID[p.ID] = p
	}
	for _, cw := range waits {
		p, ok := byID[cw.Project]
		a, found := w.agents.Get(cw.Agent)
		if !ok || p.Status == project.Archived || !found || a.Paused || a.Project != p.ID {
			w.projects.TakeChatWait(cw.Project, cw.Agent)
			continue
		}
		if p.Status != project.Active || (w.open != nil && !w.open(p)) || busy(ctl, p) {
			continue
		}
		if took, _ := w.projects.TakeChatWait(p.ID, a.ID); !took {
			continue
		}
		job := cron.Job{Name: a.Name + ": answer in the chat", Prompt: "(written when it runs)", Gateway: project.Gateway, ChatID: p.ChatID, Agent: a.Name,
			Session: project.SessionChat, TimeoutSec: 5 * 60}
		if _, err := cron.StartTask(w.jobs, ctl, job); err != nil {
			w.projects.OweChat(p.ID, a.ID) // tried again at the next look
			if w.logf != nil {
				w.logf("project %s: %s could not start answering: %v", p.ID, a.Name, err)
			}
		}
	}
}
