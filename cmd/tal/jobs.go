package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"talaria/internal/agent"
	"talaria/internal/provider"
	"talaria/internal/routine"
	"talaria/internal/runlog"
	"talaria/internal/usage"
	"time"

	"talaria/internal/activity"
	"talaria/internal/app"
	"talaria/internal/cron"
	"talaria/internal/execenv"
	"talaria/internal/gateway/chat"
	"talaria/internal/goal"
	"talaria/internal/persona"
	"talaria/internal/project"
	"talaria/internal/tool"
)

// gatewayJobTargets says which profiles and environments a job scheduled from a
// chat may name, and what the chat itself is using. They are exactly what the
// chat could switch to with /model and /env, so scheduling is no way round them.
// A setting with only one possibility offers no choice.
func gatewayJobTargets(b *chat.Backends, e *chat.Environments, current func() (string, string)) cron.Targets {
	t := cron.Targets{Current: current}
	if b != nil && len(b.Names) > 1 {
		t.Profiles, t.DefaultProfile = b.Names, b.Default
		t.CheckProfile = func(name string) error { _, err := b.Open(name); return err }
	}
	if e != nil && len(e.Names) > 1 {
		t.Environments, t.DefaultEnvironment = e.Names, e.Default
	}
	return t
}

// jobRunner runs scheduled jobs on the model profile and in the environment each
// one asks for.
//
// It resolves both before building the agent, and a job that asks for something
// it cannot have fails, with the reason delivered to its chat. It is never run on
// the default instead: nobody is watching, and a job meant for the build server
// that quietly ran on this machine, or one meant for a small local model that
// quietly ran on an expensive one, is a surprise worth a failure message.
type jobRunner struct {
	rt       *app.Runtime
	backends *chat.Backends     // nil when there is one model
	envs     *chat.Environments // nil when there is one environment
	allowed  map[int64]bool
	note     string // tells the model how its reply will be shown; cronNote if empty
	taskNote string // the same for a background task; taskNote if empty
	goals    *goal.Store
	yolo     bool
	sink     activity.Sink // tells a page who is working, if there is one; may be nil
	// routine says which profile scheduled prompts that name none run on (see config.RoutineProfileName); it is
	// asked at each run, so a change in Settings applies at once. Nil means the chat's own.
	routine func() string
	// runs keeps a short record of each run of a web chat's jobs, for the Activity view and for steering a running task.
	runs *runlog.Log
	// routines holds the routines the user recorded; a job that names one repeats it.
	routines *routine.Store
	// agents holds the user's saved agents; a task that names one (a kanban card's) works as that agent.
	agents *persona.Store
	// digest writes the scheduled "while you were away" digest, which asks no model.
	digest *digestSources
	// spend holds background work back once a spending limit is reached; nil is no limit.
	spend *usage.Cap
	// kick starts what can start on the board now; nil leaves it to the scheduler's next look.
	kick func()
	// notify tells the person a project's plan waits for them; nil tells no one.
	notify func(title, body, path string)
	// alert tells the person something they must act on now (a sign-in code), past quiet hours; nil tells no one.
	alert func(title, body, path string)
	// relay sends a staff member's answer to a chat that asked it with "@name", on whichever service that is.
	relay func(o project.Origin, text string)
}

func (r *jobRunner) run(ctx context.Context, j cron.Job) (string, error) {
	proj, inProject := r.rt.Projects().ByChat(j.Gateway, j.ChatID) // a project's work runs in a chat of its own
	if !r.allowed[j.ChatID] && !inProject {                        // private chat ID == user ID; the owner was removed from the allowlist
		return "", cron.ErrDrop
	}
	if inProject {
		held := error(nil)
		if proj.Status != project.Active {
			held = fmt.Errorf("the project %q is %s, so its work does not start; set it active again in the project's settings", proj.Name, proj.Status)
		} else if err := r.spend.ProjectPaused(proj.ID); err != nil {
			held = err
		}
		if held != nil {
			if j.Session == project.SessionAction && j.Action > 0 { // it did not run: it waits, allowed, for the project to open
				r.rt.Projects().Settle(proj.ID, j.Action, project.ActionRunning, project.ActionAllowed, "")
			}
			if j.Kind == cron.KindTask {
				return "", cron.Final(held)
			}
			return cron.Silent, nil
		}
		ctx = provider.WithLabel(ctx, provider.Label{Project: proj.ID}) // what it costs counts against the project's limit
	}
	if j.Kind == cron.KindWatch {
		return r.runWatch(ctx, j)
	}
	if j.Kind == "" && j.Name == digestName && r.digest != nil { // written from what is kept: no model, no tools, no cost
		now := time.Now()
		d := r.digest.build(digestWindow(j, now), now)
		if d.Empty {
			return cron.Silent, nil
		}
		return d.Title + "\n\n" + d.Text, nil
	}

	if err := r.spend.Paused(); err != nil {
		if j.Kind == cron.KindTask { // someone started it: they are told why it did not run, and it is not retried in a minute
			return "", cron.Final(err)
		}
		return cron.Silent, nil // a schedule or a goal: skipped quietly, the limit's own notice already said so
	}

	var named *persona.Agent
	if j.Agent != "" {
		a, ok := r.savedAgent(proj.ID, j.Agent) // a project's work is done by its own staff
		if !ok {
			return "", fmt.Errorf("there is no saved agent called %q any more", j.Agent)
		}
		if a.Paused {
			return "", cron.Final(fmt.Errorf("%s is paused: resume them on the project's Team, then start the card again", a.Name))
		}
		named = &a
	}
	var backend *chat.Backend
	profile, routineWork := j.Profile, false
	if profile == "" && j.Kind == "" && r.routine != nil { // a plain scheduled prompt that names no model: routine work
		profile = r.routine()
		routineWork = profile != ""
	}
	if profile == "" && named != nil && named.Profile != "" { // the saved agent's own model, like the chat would use it
		profile, routineWork = named.Profile, true // if it cannot be opened just now, the chat's own does the work
	}
	if profile != "" {
		b, err := r.backend(profile)
		switch {
		case err == nil:
			backend = &b
		case !routineWork: // a model the job itself names must work, or it says so
			return "", fmt.Errorf("this job runs on the %q model profile, which cannot be used: %w", profile, err)
		}
		// a routine model that cannot be opened (no key, removed) is not the job's own choice: it runs on the chat's model
	}
	var env execenv.Env
	if j.Environment != "" {
		e, err := r.environment(ctx, j.Environment)
		if err != nil {
			return "", fmt.Errorf("this job runs in the %q environment, which cannot be used: %w", j.Environment, err)
		}
		env = e
	}

	// A project's staff member works from the project: its briefing (the person's unread instructions, and what agents
	// wrote down), its notes tools, and, in a plan or report session, the prompt written now from the board as it is.
	var work *project.Workday
	if inProject && named != nil && named.Project == proj.ID && r.rt.Cards() != nil {
		work = &project.Workday{Store: r.rt.Projects(), Cards: r.rt.Cards(), Project: proj, Agent: *named, Day: project.DayOf(time.Now()), Kick: r.kick, Notify: r.notify, Card: j.Card}
		if r.agents != nil {
			work.Team = r.agents.Team(proj.ID)
		}
	}
	if j.Session != "" && work == nil {
		return "", cron.Final(errors.New("a plan, report or action session is only for a project's staff"))
	}
	var prompt, note, final, written string
	var err error
	switch j.Session {
	case project.SessionPlan:
		prompt, written = work.PlanPrompt()
	case project.SessionReport:
		prompt, written = work.ReportPrompt()
	case project.SessionChat:
		prompt, written = work.ChatPrompt()
	case project.SessionAction: // no model is asked: the allowed call is run as it was kept
	default:
		prompt, note, final, err = r.prepare(j)
		if err != nil {
			return "", err
		}
	}
	if final != "" { // there is nothing to run: this is the whole result
		return final, nil
	}
	if work != nil && j.Session == project.SessionChat { // the person's instructions are left for its next work session
		written = strings.TrimSpace(work.Written() + "\n\n" + written)
	} else if work != nil && j.Session != project.SessionAction {
		orders, earlier, err := work.Briefing()
		if err != nil {
			return "", err
		}
		if orders != "" {
			prompt = orders + "\n\n" + prompt
		}
		written = strings.TrimSpace(earlier + "\n\n" + written)
	}
	if named != nil { // it changes how the agent works, never what it may do
		note += "\n\n" + named.System()
	}
	if inProject {
		note += "\n\n" + projectNote(proj)
	}

	// Nobody is watching: risky tools run only if the job was created with allow_risky.
	approve := func(string, string) bool { return r.yolo || j.AllowRisky }
	if j.Routine != "" {
		var typed []string
		if r.routines != nil {
			if rt, ok := r.routines.Get(j.Routine); ok {
				typed = rt.Typed()
			}
		}
		approve = routineApprove(r.yolo || j.AllowRisky, typed)
	}
	a := r.rt.NewAgent(app.AgentOptions{
		Approve:     approve,
		ExtraSystem: note,
		// Only for the activity log, which says whose job made each call. A job has no
		// cron tools: it must not schedule more jobs.
		Origin: "job:" + j.ID, Gateway: j.Gateway, ChatID: j.ChatID, NoCron: true, Activity: r.sink,
		Card: cardOf(j),
		// A project's work never sees the person's own notes or conversations; its staff keep the project's.
		Private: inProject,
		// The morning brief may leave suggestions for the user to start or hide; no other job proposes anything.
		Suggest: j.Kind == "" && j.Name == briefName,
	})
	if j.Untrusted {
		a.MarkUntrusted() // what it was handed came from outside
	}
	// A card that runs after others is handed what they reported, read now so a rerun gets their latest. It is other
	// agents' work, perhaps from pages they read, so the run starts as one that has read outside text.
	if j.Card != "" && j.Kind == cron.KindTask && j.Session == "" && r.rt.Cards() != nil {
		// The kept task may carry a shortened copy of the card (the scheduler keeps 4000 bytes): it is asked the whole.
		if whole, ok := r.rt.Cards().TaskPrompt(j.Card); ok && strings.HasPrefix(prompt, "You have been given a card") {
			prompt = whole
		}
	}
	if j.Card != "" && j.Kind == cron.KindTask && r.rt.Cards() != nil {
		if earlier := r.rt.Cards().EarlierReports(j.Card); earlier != "" {
			prompt += "\n\n" + earlier
			a.MarkUntrusted()
		}
	}
	if work != nil {
		project.RegisterWorkday(a.Tools, *work, j.Session)
		if written != "" { // what agents wrote is information, perhaps from pages they read
			prompt += "\n\n" + written
			a.MarkUntrusted()
		}
	}
	a.RefuseRisky = j.Routine != "" // a routine clicks and types as shown, but never deletes or posts
	if named != nil && named.ReadOnly {
		a.ReadOnly = true // a look-only agent gets nothing that needs approval, whatever the card allowed
	}
	if named != nil && len(named.Scopes) > 0 {
		a.ToolAllowed = named.AllowsTool
	}
	if r.sink != nil {
		id := activity.ID(ctx)
		a.OnToolStart = func(name, _ string) { activity.Note(r.sink, id, name) }
	}
	if backend != nil {
		a.Provider, a.Model = backend.Provider, backend.Model
	}
	if inProject { // its files are kept in the project's own folder, wherever it runs
		base := env
		if base == nil {
			base = r.rt.Env()
		}
		if base != nil {
			if rooted, err := execenv.NewRooted(base, proj.Folder()); err == nil {
				env = rooted
			}
		}
	}
	if env != nil {
		r.rt.UseEnvironment(a, env)
	}
	if signIn := env; r.alert != nil {
		if signIn == nil {
			signIn = r.rt.Env()
		}
		if signIn != nil { // nobody may be watching this run, so a GitHub sign-in code is also sent to the person
			path := "/"
			if inProject {
				path = "/#projects/" + proj.ID
			}
			tool.RegisterGitSignIn(a.Tools, signIn, func(title, body string) { r.alert(title, body, path) })
		}
	}
	pending := 0
	if j.Routine != "" && r.routines != nil {
		routine.RegisterTools(a.Tools, r.routines, j.Routine) // it may suggest a fix to a step; the owner decides
		pending = r.routines.Pending(j.Routine)
	}
	if j.Session == project.SessionAction {
		return r.carryOut(ctx, a, work, j)
	}
	// A project's staff cannot ask anyone while they work: a call that needs the person's approval is kept on the
	// project's Needs you list, exactly as asked, and the task goes on without it.
	if work != nil && !(r.yolo || j.AllowRisky) {
		a.Defer = func(_ context.Context, req agent.Request) (string, bool) {
			kept, dup, err := r.rt.Projects().Ask(project.Action{Project: proj.ID, Agent: named.ID, Who: named.Name, Card: j.Card,
				Tool: req.Tool, Args: req.Args, Shown: req.Shown, Why: req.Why, Flagged: req.Flagged})
			if err != nil {
				return "error: not done, and it could not be kept for approval: " + err.Error(), true
			}
			if !dup {
				r.rt.Projects().Log(proj.ID, named.ID, named.Name, project.EntryAction, "Asks your approval: "+kept.Describe())
				if r.notify != nil {
					r.notify(proj.Name+": "+named.Name+" needs your OK", kept.Describe(), "/#projects/"+proj.ID)
				}
			}
			return project.WaitingNote(dup), true
		}
	}
	reply, err := r.runRecorded(ctx, a, j, prompt)
	if work != nil && j.Session == project.SessionChat { // the answer is posted in the project's chat
		what := strings.TrimSpace(reply)
		if err != nil {
			what = "I could not answer just now: " + err.Error()
		}
		if what != "" {
			r.rt.Projects().Log(proj.ID, named.ID, named.Name, project.EntryAnswer, what)
			if r.notify != nil {
				r.notify(proj.Name+": "+named.Name+" answered", what, "/#projects/"+proj.ID)
			}
			if r.relay != nil { // asked with "@name" from another chat: the answer goes there too
				if to, err := r.rt.Projects().TakeAnswerTo(proj.ID, named.ID); err == nil {
					for _, o := range to {
						r.relay(o, named.Name+" ("+proj.Name+"):\n"+what)
					}
				}
			}
		}
	}
	if work != nil && j.Card != "" { // the journal keeps what each card came to, day by day
		what := reply
		if err != nil {
			what = "It did not finish: " + err.Error()
		}
		title := j.Name
		if c, cerr := r.rt.Cards().Get(project.Gateway, proj.ChatID, j.Card); cerr == nil {
			title = c.Title
		}
		r.rt.Projects().Log(proj.ID, named.ID, named.Name, project.EntryResult, title+": "+what)
	}
	if j.Routine != "" && r.routines != nil && err == nil {
		if n := r.routines.Pending(j.Routine) - pending; n > 0 {
			reply += fmt.Sprintf("\n\nI did %d step(s) differently from how they were recorded. I have not changed the routine: `tal routines` shows what I would change, for you to accept or drop.", n)
		}
	}
	if err != nil && a.Acted() {
		// It had already done something. The scheduler tries a failed one-shot again; this one it must not.
		return reply, cron.Acted(err)
	}
	if err != nil && work != nil && j.Session == project.SessionChat {
		// Its failure is already in the chat, as its answer (and sent to whoever asked with "@name"): trying again
		// would post it again, once a try, for one question. The person asks again when they like.
		return reply, cron.Final(err)
	}
	return reply, err
}

// savedAgent finds one of a project's staff by name, or, with project "", one of the user's own saved agents.
func (r *jobRunner) savedAgent(project, name string) (persona.Agent, bool) {
	if r.agents == nil {
		return persona.Agent{}, false
	}
	return r.agents.Member(project, name)
}

func (r *jobRunner) backend(name string) (chat.Backend, error) {
	if r.backends == nil || !slices.Contains(r.backends.Names, name) {
		return chat.Backend{}, errors.New("the gateway does not offer it any more")
	}
	return r.backends.Open(name)
}

func (r *jobRunner) environment(ctx context.Context, name string) (execenv.Env, error) {
	if r.envs == nil || !slices.Contains(r.envs.Names, name) {
		return nil, errors.New("the gateway does not offer it any more")
	}
	return r.envs.Get(ctx, name)
}

// prepare says what a job is to be asked and told. An ordinary job and a task
// carry their prompt; a goal check-in is written fresh from the goal as it
// stands, so it needs no memory of the last one. A check-in for a goal that is
// no longer open is dropped, and one that has used its allowance of check-ins
// pauses the goal and says so instead of running.
func (r *jobRunner) prepare(j cron.Job) (prompt, note, final string, err error) {
	if j.Routine != "" { // the steps are read now, so a routine the user has edited or deleted is run as it is
		if r.routines == nil {
			return "", "", "", cron.ErrDrop
		}
		rt, ok := r.routines.Get(j.Routine)
		if !ok {
			return "", "", "", cron.ErrDrop
		}
		note = r.taskNote
		if note == "" {
			note = taskNote
		}
		return rt.Prompt(), note, "", nil
	}
	switch j.Kind {
	case cron.KindTask:
		note = r.taskNote
		if note == "" {
			note = taskNote
		}
		return j.Prompt, note, "", nil
	case cron.KindGoal:
		if r.goals == nil {
			return "", "", "", cron.ErrDrop
		}
		g, err := r.goals.GetAny(j.Goal)
		if err != nil || g.Status != goal.Open {
			return "", "", "", cron.ErrDrop // finished, paused, dropped or deleted since this was scheduled
		}
		if g.Checkins >= g.MaxCheckins {
			paused, err := r.goals.Update(g.Gateway, g.ChatID, g.ID, func(x *goal.Goal) error {
				x.Status = goal.Paused
				x.AddNote(time.Now(), fmt.Sprintf("Paused after %d check-ins without hearing from the user.", x.Checkins))
				return nil
			})
			if err != nil {
				return "", "", "", err
			}
			r.rt.Cron.UnscheduleGoal(paused.ID)
			return "", "", fmt.Sprintf("I have checked in on this %d times since you last wrote, so I have paused it rather than carry on unasked. "+
				"Tell me how it should go on, and I will resume it (or: goals resume %s).\n\n%s", paused.Checkins, paused.ID, goal.Describe(paused, time.Time{})), nil
		}
		g, err = r.goals.Update(g.Gateway, g.ChatID, g.ID, func(x *goal.Goal) error {
			x.Checkins++
			x.LastCheckin = time.Now()
			return nil
		})
		if err != nil {
			return "", "", "", err
		}
		note = r.note
		if note == "" {
			note = cronNote
		}
		return goal.CheckinPrompt(g), note, "", nil
	}
	note = r.note
	if note == "" {
		note = cronNote
	}
	return j.Prompt, note, "", nil
}

// runRecorded runs the agent and writes down what it did: each tool it used (what it was asked, scrubbed), the files
// it made, and what it reported. It also lets the user steer it: anything they add while it works is read at its next
// step. Only a web chat's jobs are recorded; the rest run as they always did.
func (r *jobRunner) runRecorded(ctx context.Context, a *agent.Agent, j cron.Job, prompt string) (string, error) {
	source := strings.ToLower(j.Kind)
	if source == "" {
		source = "job" // a plain scheduled prompt; left empty it was counted as a chat
	}
	ctx = provider.WithLabel(ctx, provider.Label{Source: source, Agent: j.Agent, Background: true}) // for what it costs, and the spending limit
	if r.runs == nil || j.Gateway != "web" {
		return a.Run(ctx, prompt)
	}
	rid := r.runs.Begin(j.ID, j.Name, j.Kind, j.Gateway, j.ChatID, prompt, a.Model, j.Parent)
	r.runs.Mark(rid, j.Untrusted, j.Agent)
	prevStart := a.OnToolStart
	a.OnToolStart = func(name, args string) {
		if prevStart != nil {
			prevStart(name, args)
		}
		r.runs.Step(rid, name, briefArgs(a, name, args))
	}
	prevArt := a.OnToolArtifact
	a.OnToolArtifact = func(name string, art json.RawMessage) {
		if prevArt != nil {
			prevArt(name, art)
		}
		var d struct{ Kind, ID, Name, MIME string }
		if json.Unmarshal(art, &d) == nil && d.Kind == "document" && d.ID != "" {
			r.runs.AddFile(rid, runlog.File{ID: d.ID, Name: d.Name, MIME: d.MIME})
		}
	}
	a.Interject = func() []string { return r.runs.Take(rid) }
	reply, err := a.Run(ctx, prompt)
	switch {
	case err == nil && strings.TrimSpace(reply) == cron.Silent:
		r.runs.End(rid, runlog.Done, "Nothing to report.")
	case err == nil:
		r.runs.End(rid, runlog.Done, a.Safe(reply))
	case ctx.Err() != nil:
		r.runs.End(rid, runlog.Cancelled, "Stopped before it finished.")
	default:
		r.runs.End(rid, runlog.Failed, a.Safe("error: "+err.Error()))
	}
	return reply, err
}

// briefArgs says in a short line what a tool was asked, for the record of a run: the tool's own account of its
// arguments where it has one (so a typed password is never written), else the values of a plain JSON object, with
// secrets removed. It is never what the tool read or returned.
func briefArgs(a *agent.Agent, name, args string) string {
	if t, ok := a.Tools.Get(name); ok && t.LogArgs != nil {
		args = t.LogArgs(json.RawMessage(args))
	}
	var m map[string]any
	if json.Unmarshal([]byte(args), &m) == nil && len(m) == 0 {
		return "" // a call that was asked nothing
	}
	if len(m) > 0 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var parts []string
		for _, k := range keys {
			if s, ok := m[k].(string); ok {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			args = strings.Join(parts, " · ")
		}
	}
	return a.Safe(args)
}

// routineTools are the browser actions a routine may take without asking: it is repeating what the user did by hand.
var routineTools = []string{"browser_click", "browser_type", "browser_press", "browser_select"}

// routineApprove is the approver of a run that repeats a routine. It says yes to those browser actions and to
// nothing else (no shell, no files, no mail). A call flagged because it follows something read outside is refused,
// except typing the very text the user typed when recording (typed): once a page has been read, typing asks first,
// and a routine has nobody to ask, but what it was shown to type is the user's own. A call that would delete or post
// is refused before it gets here (Agent.RefuseRisky). With wider is set the job already had leave to use risky tools,
// which a routine does not narrow.
func routineApprove(wider bool, typed []string) func(name, args string) bool {
	return func(name, args string) bool {
		if wider {
			return true
		}
		base := agent.BaseTool(name)
		if !slices.Contains(routineTools, base) || base != name && !agent.IsFlagged(name) {
			return false
		}
		if !agent.IsFlagged(name) {
			return true
		}
		if base != "browser_type" {
			return false
		}
		var a struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(args), &a) != nil || strings.TrimSpace(a.Text) == "" {
			return false
		}
		return slices.ContainsFunc(typed, func(t string) bool { return strings.TrimSpace(t) == strings.TrimSpace(a.Text) })
	}
}

// projectNote tells a project's task which project it works for, and what the project is about.
func projectNote(p project.Project) string {
	note := fmt.Sprintf("This work is for the project %q, one of the user's projects. Its files are kept in its own folder.", p.Name)
	if p.Brief != "" {
		note += " The project's brief, as the user wrote it:\n\n" + p.Brief
	}
	return note
}

// carryOut runs one call the person allowed from a project's Needs you list, exactly as it was kept, and tells the
// staff member who asked how it went (at the start of its next session).
func (r *jobRunner) carryOut(ctx context.Context, a *agent.Agent, work *project.Workday, j cron.Job) (string, error) {
	st := work.Store
	act, err := st.ActionOf(work.Project.ID, j.Action)
	if err != nil {
		return "", cron.Final(err)
	}
	if act.Agent != work.Agent.ID {
		return "", cron.Final(errors.New("that request was not asked for by this staff member"))
	}
	if act.Status != project.ActionRunning {
		return "", cron.Final(errors.New("that request is not waiting to run (it may have run already)"))
	}
	out, cerr := a.CallApproved(ctx, act.Tool, json.RawMessage(act.Args))
	status, text := project.ActionDone, out
	if cerr != nil {
		status, text = project.ActionFailed, cerr.Error()
	}
	st.Settle(act.Project, act.ID, project.ActionRunning, status, text)
	short := text
	if rs := []rune(short); len(rs) > 600 {
		short = string(rs[:599]) + "…"
	}
	if status == project.ActionDone {
		st.Log(act.Project, act.Agent, act.Who, project.EntryAction, "Done with your approval: "+act.Describe()+"\n"+short)
		st.Instruct(act.Project, []string{act.Agent}, false, "Your request was allowed and has been carried out, exactly as you asked: "+act.Describe()+"\nResult: "+short)
		return "Carried out with approval: " + act.Describe() + "\n\n" + text, nil
	}
	st.Log(act.Project, act.Agent, act.Who, project.EntryAction, "Allowed, but it failed: "+act.Describe()+"\n"+short)
	if r.notify != nil { // what you allowed did not happen: a post that needs a sign-in, say
		r.notify(work.Project.Name+": what you allowed did not go through", short, "/#projects/"+act.Project)
	}
	st.Instruct(act.Project, []string{act.Agent}, false, "Your request was allowed, but carrying it out failed: "+act.Describe()+"\nError: "+short)
	err = errors.New(text)
	if a.Acted() {
		return "", cron.Acted(cron.Final(err)) // it may have happened: it is not run again
	}
	return "", cron.Final(err)
}

// cardOf is the board card a job does, for a card's own task; "" for anything else.
func cardOf(j cron.Job) string {
	if j.Kind == cron.KindTask && j.Session == "" {
		return j.Card
	}
	return ""
}
