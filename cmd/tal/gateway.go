package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"talaria/internal/docsearch"
	"talaria/internal/evals"
	"talaria/internal/kanban"
	"talaria/internal/persona"
	"talaria/internal/phone"
	"talaria/internal/project"
	"talaria/internal/routine"
	"talaria/internal/routing"
	"talaria/internal/runlog"
	"talaria/internal/trigger"
	"talaria/internal/usage"
	"talaria/internal/webhook"
	"time"

	"talaria/internal/activity"
	"talaria/internal/agent"
	"talaria/internal/app"
	"talaria/internal/config"
	"talaria/internal/cron"
	"talaria/internal/execenv"
	"talaria/internal/gateway/chat"
	"talaria/internal/gateway/discord"
	"talaria/internal/gateway/slack"
	"talaria/internal/gateway/teams"
	"talaria/internal/gateway/telegram"
	"talaria/internal/gateway/whatsapp"
	"talaria/internal/guard"
	"talaria/internal/metrics"
	"talaria/internal/ops"
	"talaria/internal/provider"
	"talaria/internal/subagent"
	"talaria/internal/version"
	"talaria/internal/web"
)

// gatewayPool is the set of environments chats may use, shared by every chat
// service so that one container serves them all. Environments start when first
// asked for; the default one, which Talaria has already started, is in it from
// the beginning. Closing the pool stops what it started, and the default too.
func gatewayPool(cfg *config.Config, defName string, def execenv.Env, fence *execenv.Fence, getenv func(string) string, log *slog.Logger) *execenv.Pool {
	if def == nil {
		def = execenv.Local{Fence: fence}
	}
	pool := execenv.NewPool(func(ctx context.Context, name string) (execenv.Env, error) {
		if name == execenv.LocalName {
			return execenv.Local{Fence: fence}, nil
		}
		spec, ok := cfg.Environments[name]
		if !ok {
			return nil, fmt.Errorf("no environment named %q", name)
		}
		log.Info(fmt.Sprintf("environment %s: starting (%s)", name, spec.Summary()))
		env, err := execenv.Open(ctx, name, spec, getenv)
		if err != nil {
			return nil, err
		}
		log.Info(fmt.Sprintf("environment %s: ready: %s", name, env.Describe()))
		return env, nil
	})
	pool.Put(defName, def)
	return pool
}

// gatewayEnvironments sets up /env for one chat service: the environments its
// chats may switch between are the ones the config offers it plus the one the
// gateway started in. It returns nil when none is offered, which leaves
// switching off.
func gatewayEnvironments(cfg *config.Config, offered []string, defName string, pool *execenv.Pool, apply func(*agent.Agent, execenv.Env)) *chat.Environments {
	if len(offered) == 0 {
		return nil
	}
	names := append([]string{defName}, offered...)
	slices.Sort(names)
	names = slices.Compact(names)

	return &chat.Environments{
		Default: defName,
		Names:   names,
		Summary: func(name string) string {
			if name == execenv.LocalName {
				return "this machine (built in)"
			}
			return cfg.Environments[name].Summary()
		},
		Running: pool.Running,
		Get:     pool.Get,
		Apply:   apply,
	}
}

// switchableBy says, for `tal env`, which chat services may switch to an environment.
func switchableBy(cfg *config.Config, name string) string {
	var who []string
	if slices.Contains(cfg.Telegram.Environments, name) {
		who = append(who, "Telegram")
	}
	if slices.Contains(cfg.Discord.Environments, name) {
		who = append(who, "Discord")
	}
	if slices.Contains(cfg.Slack.Environments, name) {
		who = append(who, "Slack")
	}
	if slices.Contains(cfg.WhatsApp.Environments, name) {
		who = append(who, "WhatsApp")
	}
	if len(who) == 0 {
		return ""
	}
	return "  (" + strings.Join(who, " and ") + " chats may switch to it)"
}

// service is one chat service the gateway runs: how to reach it, who may use it,
// and the scheduler that delivers its jobs.
type service struct {
	name      string // "telegram": what jobs record as their gateway
	allowed   map[int64]bool
	envs      *chat.Environments
	markdown  bool
	run       func(ctx context.Context) error
	send      func(ctx context.Context, chatID int64, text string)
	selection func(chatID int64) (profile, environment string)
	// sched runs this service's scheduled jobs, background tasks and goal check-ins.
	sched *cron.Scheduler
	// sink, if set, is told who is working for this service's chats, for a page that shows it.
	sink activity.Sink
}

// serviceAllowlist reads who may use a service: the environment variable if
// set, else the config file.
func serviceAllowlist(getenv func(string) string, envVar string, fromConfig []int64) (map[int64]bool, error) {
	allowed := map[int64]bool{}
	if v := getenv(envVar); v != "" {
		var err error
		if allowed, err = parseIDs(v); err != nil {
			return nil, fmt.Errorf("%s: %w", envVar, err)
		}
		return allowed, nil
	}
	for _, id := range fromConfig {
		allowed[id] = true
	}
	return allowed, nil
}

// phoneAllowlist is serviceAllowlist for WhatsApp, whose users are phone numbers: the variable may write them with a
// plus sign and spaces.
func phoneAllowlist(getenv func(string) string, envVar string, fromConfig config.Phones) (map[int64]bool, error) {
	allowed := map[int64]bool{}
	if v := getenv(envVar); v != "" {
		for _, f := range strings.Split(v, ",") {
			if strings.TrimSpace(f) == "" {
				continue
			}
			n, err := config.ParsePhone(f)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", envVar, err)
			}
			allowed[n] = true
		}
		return allowed, nil
	}
	for _, n := range fromConfig {
		allowed[n] = true
	}
	return allowed, nil
}

// slackAllowlist is serviceAllowlist for Slack, whose users are member IDs like U01ABCDEF2G.
func slackAllowlist(getenv func(string) string, fromConfig []string) (map[int64]bool, error) {
	if v := getenv("TALARIA_SLACK_ALLOWED_USERS"); v != "" {
		allowed, err := slack.ParseUsers(v)
		if err != nil {
			return nil, fmt.Errorf("TALARIA_SLACK_ALLOWED_USERS: %w", err)
		}
		return allowed, nil
	}
	allowed, err := slack.UsersFrom(fromConfig)
	if err != nil {
		return nil, fmt.Errorf("slack.allowed_users: %w", err)
	}
	return allowed, nil
}

func orNotSet(s string) string {
	if s == "" {
		return "not set"
	}
	return s
}

func onOff(b bool) string { return map[bool]string{true: "on", false: "off"}[b] }

func runGateway(c *cli) error {
	ctx := c.ctx
	tgToken, dcToken := c.cfg.TelegramToken(c.getenv), c.cfg.DiscordToken(c.getenv)
	slBot, slApp := c.cfg.SlackToken(c.getenv), c.cfg.SlackAppToken(c.getenv)
	waToken := c.cfg.WhatsAppToken(c.getenv)
	tmID, tmPassword, tmTenant := c.cfg.TeamsApp(c.getenv)
	webSet, webProblems, webOn := webConfig(c.getenv)
	if (tmID == "") != (tmPassword == "") {
		return errors.New("Teams needs both TALARIA_TEAMS_APP_ID (the Azure Bot's Microsoft App ID) and TALARIA_TEAMS_APP_PASSWORD (a client secret of that app)")
	}
	if tmID != "" && !webOn {
		return errors.New("Teams also needs the web app (TALARIA_WEB_PASSWORD), because Microsoft delivers messages by calling it on a public https address")
	}
	if tgToken == "" && dcToken == "" && slBot == "" && slApp == "" && waToken == "" && !webOn {
		return errors.New("set TALARIA_TELEGRAM_TOKEN to the token from @BotFather, TALARIA_DISCORD_TOKEN to a Discord bot's token, " +
			"TALARIA_SLACK_TOKEN and TALARIA_SLACK_APP_TOKEN for Slack, TALARIA_WHATSAPP_TOKEN for WhatsApp, " +
			"or TALARIA_WEB_PASSWORD to serve the web app (or telegram.token_env / discord.token_env in the config file)")
	}
	if (slBot == "") != (slApp == "") {
		return errors.New("Slack needs both tokens: TALARIA_SLACK_TOKEN (the bot token, xoxb-) and TALARIA_SLACK_APP_TOKEN (the app-level token, xapp-, with connections:write)")
	}
	if waToken != "" {
		if missing := whatsAppMissing(c.cfg, c.getenv, webOn); len(missing) > 0 {
			return errors.New("WhatsApp also needs " + strings.Join(missing, ", "))
		}
	}
	if len(webProblems) > 0 {
		return errors.New(strings.Join(webProblems, "; "))
	}
	pause := newPauseState(c.home)
	// logf speaks the Logf dialect the gateways, the web server and the
	// schedulers take, reporting through the process logger.
	logf := func(format string, args ...any) { c.log.Info(fmt.Sprintf(format, args...)) }

	envDesc := ""
	if c.env != nil {
		envDesc = c.env.Describe()
	}
	var pool *execenv.Pool
	if len(c.cfg.Telegram.Environments) > 0 || len(c.cfg.Discord.Environments) > 0 || len(c.cfg.Slack.Environments) > 0 || len(c.cfg.WhatsApp.Environments) > 0 || len(c.cfg.Teams.Environments) > 0 {
		pool = gatewayPool(c.cfg, c.defEnv, c.env, buildFence(c.cfg, config.Path(c.home, c.getenv), c.home), c.getenv, c.log)
		defer pool.Close() // stops every environment the chats started, and the default one too
	}
	backends := gatewayBackends(c.cfg, c.res, c.p, c.getenv, c.health, c.log)
	c.rt.SetHelpers(helperModels(backends, func(name string) string { return modelNote(c.cfg, c.health, name) }))
	// The agents the person saved under Agents can be handed tasks by name; the main agent cannot add or remove them.
	agents := &persona.Store{Path: filepath.Join(c.home, "agents.json")}
	c.rt.SetNamed(namedAgents(agents))
	// "@name do this" at the start of a message hands that message to the saved agent.
	savedPersonas := func() []chat.Persona {
		var out []chat.Persona
		for _, a := range agents.List() {
			out = append(out, chat.Persona{Name: a.Name, System: a.System(), Profile: a.Profile, ReadOnly: a.ReadOnly, AllowTool: a.AllowsTool})
		}
		return out
	}
	c.rt.SetAgents(agents, c.cfg.ProfileNames) // the agent may suggest one; the user approves each
	staffing := projectStaffing(c, agents, backends)
	c.rt.SetStaffing(staffing)
	// The board: a Ready card that has an agent starts as a background task, and follows it to Review.
	var board *kanban.Dispatcher
	if cards := c.rt.Cards(); cards != nil {
		board = &kanban.Dispatcher{Cards: cards, Jobs: c.rt.Cron, Logf: func(f string, a ...any) { c.log.Warn(fmt.Sprintf(f, a...)) },
			Known: func(gw string, chatID int64, name string) bool {
				if p, ok := c.rt.Projects().ByChat(gw, chatID); ok { // a project's cards are done by its own staff
					_, ok := agents.Member(p.ID, name)
					return ok
				}
				for _, n := range c.rt.SavedAgentNames() {
					if strings.EqualFold(n, name) {
						return true
					}
				}
				return false
			},
			// A project's staff member works within its hours: its cards wait while it is paused or off.
			Held: func(gw string, chatID int64, name string) string {
				p, ok := c.rt.Projects().ByChat(gw, chatID)
				if !ok {
					return ""
				}
				a, ok := agents.Member(p.ID, name)
				if !ok {
					return ""
				}
				return offDuty(a, p.HoursOf(a), time.Now())
			},
			// A project runs as many of its cards at once as it allows, and none while it is paused or past its budget.
			Room: func(gw string, chatID int64) (int, bool, string) {
				p, ok := c.rt.Projects().ByChat(gw, chatID)
				if !ok {
					return 0, false, ""
				}
				if p.Status != project.Active {
					return 0, true, fmt.Sprintf("the project is %s; set it active again to start its cards", p.Status)
				}
				if err := c.spend.ProjectPaused(p.ID); err != nil {
					return 0, true, err.Error()
				}
				return min(p.Running, c.cfg.Parallel()), true, ""
			}}
		c.rt.SetKanban(board)
	}
	// "When this happens on my phone, do that": the phone reports events, and each one starts a background job in the web chat.
	triggers := &trigger.Store{Path: filepath.Join(c.home, "triggers.json")}
	if hub := c.rt.Phone(); hub != nil {
		hub.Triggers = func() []phone.Spec { return trigger.Specs(triggers) }
		hub.OnEvent = func(id string, data json.RawMessage) {
			var d map[string]any
			json.Unmarshal(data, &d)
			t, ok := triggers.Fire(id, time.Now())
			if !ok {
				return
			}
			if _, err := c.rt.Cron.AddNow(cron.Job{Name: tidy("Phone: "+t.Describe(), 60, "Phone event"), Prompt: trigger.Prompt(t, d), Gateway: "web", ChatID: web.ChatID}); err != nil {
				c.log.Warn("a phone event could not start its job: " + err.Error())
				return
			}
			if t.Once {
				hub.PushTriggers()
			}
		}
		c.rt.SetTriggers(triggers)
	}
	docFolders := &docsearch.Folders{}
	docFolders.Set(c.cfg.DocSearch.Folders)
	var docIndex *docsearch.Index
	if !c.cfg.DocSearch.Off {
		src := docsearch.Sources{Folders: docFolders.Get, Notes: func() string { return c.rt.Notes().Prompt() }}
		if fs := c.rt.Files(); fs != nil {
			src.Library = fs
		}
		if ix, err := docsearch.Open(filepath.Join(c.home, "docsearch.db"), src, func(f string, a ...any) { c.log.Warn(fmt.Sprintf(f, a...)) }); err != nil {
			c.log.Warn("search over your files is off: " + err.Error())
		} else {
			docIndex = ix
			ix.Run(c.ctx)
			c.rt.SetDocs(ix)
			defer ix.Close()
		}
	}
	evalStore := &evals.Store{Path: filepath.Join(c.home, "evals.json")}
	c.rt.SetModels(modelList(c.cfg, backends, c.health, evalStore))
	// A model that failed a moment ago is not what the router picks for the next message.
	backends.Resting = func(name string) bool { st := c.health.Get(name); return !st.Working && time.Now().Before(st.Until) }
	learn := &routing.Store{Path: filepath.Join(c.home, "routing.json")}
	router := &chat.RouterBox{}
	router.Set(chat.RouterSettings{Smart: c.cfg.Routing.Smart, Profile: c.cfg.Routing.Profile, Learn: c.cfg.Routing.Learning()})

	var webHub *web.Hub // the web app's hub, once it is made: it is also what shows who is working

	// newAgent makes the function a service uses to build a chat's agent.
	newAgent := func(s *service, note string, selection func(int64) (string, string)) func(int64, func(string, string) bool) *agent.Agent {
		return func(chatID int64, approve func(name, args string) bool) *agent.Agent {
			if c.yolo {
				approve = func(string, string) bool { return true }
			}
			var handoff func(context.Context, string, string) (string, error)
			if s.name == "web" && webHub != nil { // only the web app can show the agent's tab and wait for the user at it
				handoff = webHub.Handoff
			}
			return c.rt.NewAgent(app.AgentOptions{
				Approve: approve, ExtraSystem: note + agencyNote(c.rt), ChatID: chatID, Gateway: s.name, Tasks: s.sched, Activity: s.sink, Handoff: handoff,
				// A job scheduled from this chat starts out with what the chat is using now.
				Jobs: gatewayJobTargets(backends, s.envs, func() (string, string) { return selection(chatID) }),
			})
		}
	}

	// attach gives a service its scheduler, and the commands and hooks that
	// connect its chats to background tasks and goals.
	runs := &runlog.Log{Path: filepath.Join(c.home, "runs.json")}
	// What the digest is written from; the web service adds what is waiting for the person once it exists.
	digestZone, _ := calendarZone(c.cfg, c.getenv)
	digestSrc := &digestSources{home: c.home, zone: digestZone, runs: runs, watches: c.rt.Watches(), goals: c.rt.Goals(), cards: c.rt.Cards(),
		ledger: func() *usage.Ledger { return c.ledger }, prices: usagePrices(c.cfg),
		projects: projectLines(c.rt.Projects(), agents, c.rt.Cards(), func(id string) float64 { return c.ledger.ProjectCost(id, usagePrices(c.cfg)) })}
	c.rt.SetDigest(func(span time.Duration) string {
		now := time.Now()
		return digestSrc.build(now.Add(-span), now).Text
	})
	routines := &routine.Store{Path: filepath.Join(c.home, "routines.json")}
	days := &workday{projects: c.rt.Projects(), agents: agents, jobs: c.rt.Cron, logf: func(f string, a ...any) { c.log.Warn(fmt.Sprintf(f, a...)) },
		open: func(p project.Project) bool { return c.spend.ProjectPaused(p.ID) == nil }}
	if staffing != nil {
		staffing.Kick = func() { go days.poke() } // a request allowed from a chat runs as soon as there is room
		staffing.Parallel = c.cfg.Parallel
	}
	// Every service by name, for an answer a project's staff member owes a chat on another service.
	var servicesMu sync.Mutex
	byName := map[string]*service{}
	relay := func(o project.Origin, text string) {
		servicesMu.Lock()
		to := byName[o.Gateway]
		servicesMu.Unlock()
		if to != nil && to.send != nil && to.allowed[o.ChatID] {
			to.send(context.Background(), o.ChatID, text)
		}
	}
	// "@Kai …" in any chat goes to that staff member, in its project's chat; its answer comes back to that chat.
	mention := func(s *service) func(chatID int64, text string) (string, bool) {
		return func(chatID int64, text string) (string, bool) {
			return mentionStaff(c.rt.Projects(), agents, s.name, chatID, text, func() { go days.poke() })
		}
	}
	var projectNotice func(title, body, path string) // set once the web app's notices exist
	var urgentNotice func(title, body, path string)  // the same, never kept quiet: a sign-in code lasts minutes
	attach := func(s *service, logf func(string, ...any)) (map[string]chat.Command, func(int64), func(int64) int) {
		note := cronNote
		taskText := taskNote
		if s.markdown {
			note, taskText = cronNoteMarkdown, taskNoteMarkdown
		}
		servicesMu.Lock()
		byName[s.name] = s
		servicesMu.Unlock()
		runner := &jobRunner{relay: relay, rt: c.rt, backends: backends, envs: s.envs, allowed: s.allowed, note: note, taskNote: taskText, goals: c.rt.Goals(), yolo: c.yolo, sink: s.sink, runs: runs, routines: routines,
			routine: c.cfg.RoutineProfileName, agents: agents, digest: digestSrc, spend: c.spend}
		runner.kick = func() { board.Sweep(s.name, s.sched) }
		runner.notify = func(title, body, path string) {
			if projectNotice != nil {
				projectNotice(title, body, path)
			}
		}
		runner.alert = func(title, body, path string) {
			if urgentNotice != nil {
				urgentNotice(title, body, path)
			}
		}
		s.sched = &cron.Scheduler{
			Store:    c.rt.Cron,
			Gateway:  s.name,
			Exec:     runner.run,
			Paused:   pause.Paused,
			Parallel: c.cfg.Parallel, // Settings can change it while it runs
			Activity: s.sink,
			// A card follows its task, and a card that was waiting for room starts when a task ends or at the next look.
			OnFinish: board.Finished,
			OnTick: func() {
				board.Sweep(s.name, s.sched)
				if s.name == project.Gateway && !pause.Paused() && c.spend.Paused() == nil { // projects live on the web service; nothing new starts while work is paused
					days.tick(s.sched, time.Now())
				}
			},
			Deliver: func(ctx context.Context, chatID int64, text string) {
				if s.allowed[chatID] {
					s.send(ctx, chatID, text)
				} else if p, ok := c.rt.Projects().ByChat(s.name, chatID); ok { // a project's work reports to its feed
					if err := c.rt.Projects().Report(p.ID, text); err != nil {
						logf("project %s: %v", p.ID, err)
					}
				}
			},
			Logf: logf,
		}
		cmds := map[string]chat.Command{
			"tasks": {Help: "lists the background tasks running for this chat (cancel one with: tasks cancel ID, or all)", Run: func(chatID int64, args []string) string {
				return tasksCommand(c.rt.Cron, s.sched, s.name, chatID, args)
			}},
		}
		cmds["memory"] = chat.Command{Help: "shows what I know about you and what changed lately (also: memory 30 for a month, memory undo ID)", Run: func(chatID int64, args []string) string {
			return memoryCommand(c.rt.Notes(), args, time.Now())
		}}
		if gs := c.rt.Goals(); gs != nil {
			cmds["goals"] = chat.Command{Help: "lists your goals (also: goals show ID, pause ID, resume ID, done ID, drop ID)", Run: func(chatID int64, args []string) string {
				return goalsCommand(gs, c.rt.Cron, s.name, chatID, args)
			}}
		}
		if c.rt.Watches() != nil {
			cmds["watches"] = chat.Command{Help: "lists what I am watching for you (also: watches pause ID, resume ID, delete ID)", Run: func(chatID int64, args []string) string {
				return watchesCommand(c.rt.WatchBinding(s.name, chatID, nil, nil, false), args)
			}}
		}
		onUser := func(chatID int64) {
			if ws := c.rt.Watches(); ws != nil {
				ws.ResetTriggers(s.name, chatID) // the user is here: watches get a fresh allowance of changes
			}
			if gs := c.rt.Goals(); gs != nil {
				gs.ResetCheckins(s.name, chatID) // the user is here: goals get a fresh allowance of check-ins
			}
		}
		stop := func(chatID int64) int {
			n, _ := cron.CancelTasks(c.rt.Cron, s.sched, s.name, chatID, "all")
			return n
		}
		return cmds, onUser, stop
	}

	var services []*service

	if tgToken != "" {
		allowed, err := serviceAllowlist(c.getenv, "TALARIA_TELEGRAM_ALLOWED_USERS", c.cfg.Telegram.AllowedUsers)
		if err != nil {
			return err
		}
		api := telegram.NewAPI(tgToken)
		if base := c.getenv("TALARIA_TELEGRAM_API_BASE"); base != "" { // self-hosted Bot API server or a test double
			api.Base = strings.TrimRight(base, "/")
		}
		me, err := api.GetMe(ctx)
		if err != nil {
			return fmt.Errorf("telegram rejected the bot token: %w", err)
		}
		if len(allowed) == 0 {
			logf("telegram: setup mode: TALARIA_TELEGRAM_ALLOWED_USERS is empty, so the agent is disabled.")
			logf("telegram: message @%s with /whoami to get your user ID, then restart with it set.", me.Username)
		} else {
			logf("telegram: serving @%s for %d allowed user(s), default profile %s (%s), streaming %s",
				me.Username, len(allowed), c.res.Name, c.res.Model, onOff(c.cfg.Telegram.StreamReplies()))
			sharedWarning(len(allowed), func(m string) { logf("telegram: %s", m) })
		}

		s := &service{name: "telegram", allowed: allowed}
		s.envs = gatewayEnvironments(c.cfg, c.cfg.Telegram.Environments, c.defEnv, pool, c.rt.UseEnvironment)
		g := &telegram.Gateway{
			API: api, Allowed: allowed, Logf: logf,
			MessagesPerMinute: c.cfg.Limits.Messages(), Stream: c.cfg.Telegram.StreamReplies(), Environment: envDesc, Environments: s.envs, Backends: backends,
			Agents:     savedPersonas,
			Prefs:      &chat.FilePrefs{Path: filepath.Join(c.home, "telegram_chats.json")},
			OffsetPath: filepath.Join(c.home, "telegram_offset.json"),
			OutboxPath: filepath.Join(c.home, "outbox_telegram.json"),
		}
		if !c.yolo {
			g.HeldPath, g.Destructive = filepath.Join(c.home, "held_telegram.json"), c.rt.AsksOnlyToDestroy()
		}
		if gd := c.rt.Guard(); gd != nil {
			g.Permissions = guard.ChatPermissions{G: gd, Gateway: s.name}
		}
		if len(allowed) > 0 {
			// Whatever the agent is working on, from the web app or a scheduled job too, it can message the user here.
			c.rt.SetNotifier(func(ctx context.Context, text string) error {
				for id := range allowed {
					g.Send(ctx, id, text)
				}
				return nil
			})

			c.rt.SetFileSender(s.name, func(ctx context.Context, chatID int64, name string, data []byte) error {
				return g.SendFile(ctx, chatID, name, data)
			})
		}
		g.NewAgent = newAgent(s, telegramNote, g.Selection)
		s.run, s.send, s.selection = g.Run, g.Send, g.Selection
		g.Commands, g.OnUserMessage, g.StopBackground = attach(s, logf)
		g.Mention = mention(s)
		services = append(services, s)
	}

	if dcToken != "" {
		allowed, err := serviceAllowlist(c.getenv, "TALARIA_DISCORD_ALLOWED_USERS", c.cfg.Discord.AllowedUsers)
		if err != nil {
			return err
		}
		api := discord.NewAPI(dcToken)
		if base := c.getenv("TALARIA_DISCORD_API_BASE"); base != "" { // a test double
			api.Base = strings.TrimRight(base, "/")
		}
		me, err := api.GetMe(ctx)
		if err != nil {
			return fmt.Errorf("discord rejected the bot token: %w", err)
		}
		if len(allowed) == 0 {
			logf("discord: setup mode: TALARIA_DISCORD_ALLOWED_USERS is empty, so the agent is disabled.")
			logf("discord: send %s a direct message saying !whoami to get your user ID, then restart with it set.", me.Username)
		} else {
			logf("discord: serving %s for %d allowed user(s), default profile %s (%s), streaming %s",
				me.Username, len(allowed), c.res.Name, c.res.Model, onOff(c.cfg.Discord.StreamReplies()))
			sharedWarning(len(allowed), func(m string) { logf("discord: %s", m) })
		}

		s := &service{name: "discord", allowed: allowed, markdown: true}
		s.envs = gatewayEnvironments(c.cfg, c.cfg.Discord.Environments, c.defEnv, pool, c.rt.UseEnvironment)
		g := &discord.Gateway{
			API: api, Allowed: allowed, Logf: logf,
			MessagesPerMinute: c.cfg.Limits.Messages(), Stream: c.cfg.Discord.StreamReplies(), Environment: envDesc, Environments: s.envs, Backends: backends,
			Agents:     savedPersonas,
			Prefs:      &chat.FilePrefs{Path: filepath.Join(c.home, "discord_chats.json")},
			OutboxPath: filepath.Join(c.home, "outbox_discord.json"),
		}
		if !c.yolo {
			g.HeldPath, g.Destructive = filepath.Join(c.home, "held_discord.json"), c.rt.AsksOnlyToDestroy()
		}
		if gd := c.rt.Guard(); gd != nil {
			g.Permissions = guard.ChatPermissions{G: gd, Gateway: s.name}
		}
		if len(allowed) > 0 {
			// The agent can send kept files to these chats as real documents.
			c.rt.SetFileSender(s.name, func(ctx context.Context, chatID int64, name string, data []byte) error {
				return g.SendFile(ctx, chatID, name, data)
			})
		}
		g.NewAgent = newAgent(s, discordNote, g.Selection)
		s.run, s.send, s.selection = g.Run, g.Send, g.Selection
		g.Commands, g.OnUserMessage, g.StopBackground = attach(s, logf)
		g.Mention = mention(s)
		services = append(services, s)
	}

	if slBot != "" {
		allowed, err := slackAllowlist(c.getenv, c.cfg.Slack.AllowedUsers)
		if err != nil {
			return err
		}
		api := slack.NewAPI(slBot, slApp)
		if base := c.getenv("TALARIA_SLACK_API_BASE"); base != "" { // a test double
			api.Base = strings.TrimRight(base, "/")
		}
		me, err := api.AuthTest(ctx)
		if err != nil {
			return fmt.Errorf("slack rejected the bot token: %w", err)
		}
		if len(allowed) == 0 {
			logf("slack: setup mode: TALARIA_SLACK_ALLOWED_USERS is empty, so the agent is disabled.")
			logf("slack: send %s a direct message saying !whoami to get your member ID, then restart with it set.", me.User)
		} else {
			logf("slack: serving %s in %s for %d allowed user(s), default profile %s (%s), streaming %s",
				me.User, orNotSet(me.Team), len(allowed), c.res.Name, c.res.Model, onOff(c.cfg.Slack.StreamReplies()))
			sharedWarning(len(allowed), func(m string) { logf("slack: %s", m) })
		}

		s := &service{name: "slack", allowed: allowed, markdown: true}
		s.envs = gatewayEnvironments(c.cfg, c.cfg.Slack.Environments, c.defEnv, pool, c.rt.UseEnvironment)
		g := &slack.Gateway{
			API: api, BotID: me.UserID, Allowed: allowed, Logf: logf,
			MessagesPerMinute: c.cfg.Limits.Messages(), Stream: c.cfg.Slack.StreamReplies(), Environment: envDesc, Environments: s.envs, Backends: backends,
			Agents:     savedPersonas,
			Prefs:      &chat.FilePrefs{Path: filepath.Join(c.home, "slack_chats.json")},
			OutboxPath: filepath.Join(c.home, "outbox_slack.json"),
		}
		if !c.yolo {
			g.HeldPath, g.Destructive = filepath.Join(c.home, "held_slack.json"), c.rt.AsksOnlyToDestroy()
		}
		if gd := c.rt.Guard(); gd != nil {
			g.Permissions = guard.ChatPermissions{G: gd, Gateway: s.name}
		}
		if len(allowed) > 0 {
			c.rt.SetFileSender(s.name, func(ctx context.Context, chatID int64, name string, data []byte) error {
				return g.SendFile(ctx, chatID, name, data)
			})
		}
		g.NewAgent = newAgent(s, slackNote, g.Selection)
		s.run, s.send, s.selection = g.Run, g.Send, g.Selection
		g.Commands, g.OnUserMessage, g.StopBackground = attach(s, logf)
		g.Mention = mention(s)
		services = append(services, s)
	}

	// waHandler is the webhook Meta calls with WhatsApp messages. It is served by the web app, below.
	var waHandler http.Handler
	if waToken != "" {
		allowed, err := phoneAllowlist(c.getenv, "TALARIA_WHATSAPP_ALLOWED_USERS", c.cfg.WhatsApp.AllowedUsers)
		if err != nil {
			return err
		}
		api := whatsapp.NewAPI(waToken, c.cfg.WhatsAppPhoneID(c.getenv))
		if base := c.getenv("TALARIA_WHATSAPP_API_BASE"); base != "" { // a test double
			api.Base = strings.TrimRight(base, "/")
		}
		name, number, err := api.Me(ctx)
		if err != nil {
			return fmt.Errorf("whatsapp rejected the access token or phone number ID: %w", err)
		}
		if len(allowed) == 0 {
			logf("whatsapp: setup mode: TALARIA_WHATSAPP_ALLOWED_USERS is empty, so the agent is disabled.")
			logf("whatsapp: message %s (%s) with /whoami to get your number as the agent sees it, then restart with it set.", name, number)
		} else {
			logf("whatsapp: serving %s (%s) for %d allowed number(s), default profile %s (%s)", name, number, len(allowed), c.res.Name, c.res.Model)
			sharedWarning(len(allowed), func(m string) { logf("whatsapp: %s", m) })
		}
		logf("whatsapp: Meta's webhook callback is %s%s, verified with TALARIA_WHATSAPP_VERIFY_TOKEN", orNotSet(webSet.PublicURL), whatsAppPath)

		s := &service{name: "whatsapp", allowed: allowed, markdown: true}
		s.envs = gatewayEnvironments(c.cfg, c.cfg.WhatsApp.Environments, c.defEnv, pool, c.rt.UseEnvironment)
		g := &whatsapp.Gateway{
			API: api, Allowed: allowed, Logf: logf,
			VerifyToken: c.cfg.WhatsAppVerifyToken(c.getenv), AppSecret: c.cfg.WhatsAppAppSecret(c.getenv),
			MessagesPerMinute: c.cfg.Limits.Messages(), Environment: envDesc, Environments: s.envs, Backends: backends,
			Agents:     savedPersonas,
			Prefs:      &chat.FilePrefs{Path: filepath.Join(c.home, "whatsapp_chats.json")},
			OutboxPath: filepath.Join(c.home, "outbox_whatsapp.json"),
		}
		if !c.yolo {
			g.HeldPath, g.Destructive = filepath.Join(c.home, "held_whatsapp.json"), c.rt.AsksOnlyToDestroy()
		}
		if gd := c.rt.Guard(); gd != nil {
			g.Permissions = guard.ChatPermissions{G: gd, Gateway: s.name}
		}
		if len(allowed) > 0 {
			c.rt.SetFileSender(s.name, func(ctx context.Context, chatID int64, name string, data []byte) error {
				return g.SendFile(ctx, chatID, name, data)
			})
		}
		g.NewAgent = newAgent(s, whatsappNote, g.Selection)
		s.run, s.send, s.selection = g.Run, g.Send, g.Selection
		g.Commands, g.OnUserMessage, g.StopBackground = attach(s, logf)
		g.Mention = mention(s)
		waHandler = g.Handler()
		services = append(services, s)
	}

	// tmHandler is the messaging endpoint Microsoft calls with Teams messages. It is served by the web app, below.
	var tmHandler http.Handler
	if tmID != "" {
		ids := c.cfg.Teams.AllowedUsers
		if v := c.getenv("TALARIA_TEAMS_ALLOWED_USERS"); v != "" {
			ids = []string{v}
		}
		allowed, err := teams.UsersFrom(ids)
		if err != nil {
			return fmt.Errorf("teams.allowed_users: %w", err)
		}
		tokens := &teams.Tokens{AppID: tmID, Password: tmPassword, Tenant: tmTenant}
		if _, err := tokens.Token(ctx); err != nil {
			return fmt.Errorf("teams: %w", err)
		}
		if len(allowed) == 0 {
			logf("teams: setup mode: TALARIA_TEAMS_ALLOWED_USERS is empty, so the agent is disabled.")
			logf("teams: write /whoami to the bot in Teams to get your object ID, then restart with it set.")
		} else {
			logf("teams: serving %d allowed user(s), default profile %s (%s), streaming %s", len(allowed), c.res.Name, c.res.Model, onOff(c.cfg.Teams.StreamReplies()))
			sharedWarning(len(allowed), func(m string) { logf("teams: %s", m) })
		}
		logf("teams: the bot's messaging endpoint is %s%s", orNotSet(webSet.PublicURL), teamsPath)

		s := &service{name: "teams", allowed: allowed, markdown: true}
		s.envs = gatewayEnvironments(c.cfg, c.cfg.Teams.Environments, c.defEnv, pool, c.rt.UseEnvironment)
		g := &teams.Gateway{
			API: &teams.API{Tokens: tokens}, Verifier: &teams.Verifier{AppID: tmID}, Allowed: allowed, Logf: logf,
			RefsPath:          filepath.Join(c.home, "teams_refs.json"),
			MessagesPerMinute: c.cfg.Limits.Messages(), Stream: c.cfg.Teams.StreamReplies(), Environment: envDesc, Environments: s.envs, Backends: backends,
			Agents:     savedPersonas,
			Prefs:      &chat.FilePrefs{Path: filepath.Join(c.home, "teams_chats.json")},
			OutboxPath: filepath.Join(c.home, "outbox_teams.json"),
		}
		if !c.yolo {
			g.HeldPath, g.Destructive = filepath.Join(c.home, "held_teams.json"), c.rt.AsksOnlyToDestroy()
		}
		if gd := c.rt.Guard(); gd != nil {
			g.Permissions = guard.ChatPermissions{G: gd, Gateway: s.name}
		}
		g.NewAgent = newAgent(s, teamsNote, g.Selection)
		s.run, s.send, s.selection = g.Run, g.Send, g.Selection
		g.Commands, g.OnUserMessage, g.StopBackground = attach(s, logf)
		g.Mention = mention(s)
		tmHandler = g.Handler()
		services = append(services, s)
	}

	if webOn {
		allowed := map[int64]bool{web.UserID: true}
		webHub = &web.Hub{Path: filepath.Join(c.home, "web_log.json"), Served: c.health.ServedBy}
		subject := webSet.PublicURL
		if subject == "" {
			subject = "mailto:admin@localhost.invalid"
		}
		push := &web.Pusher{Path: filepath.Join(c.home, "web_push.json"), Subject: subject, Logf: logf}
		// Every notification is written down for the app's own list; the push service gets the kinds that are not muted.
		qzone, _ := calendarZone(c.cfg, c.getenv)
		notices := &web.Notices{Path: filepath.Join(c.home, "web_notices.json"), Next: push, Zone: qzone}
		webHub.Notifier = notices
		projectNotice = func(title, body, path string) { notices.Notify(title, body, "plan", path) }
		urgentNotice = func(title, body, path string) { notices.Notify(title, body, "approval", path) }
		if c.spend != nil {
			c.spend.Notify = func(title, body string) { notices.Notify(title, body, "spending", "/#settings/models") }
		}
		s := &service{name: "web", allowed: allowed, markdown: true, sink: webHub}
		eng := &chat.Engine{
			T: webHub, Allowed: allowed, Logf: logf, Stream: true, MessagesPerMinute: c.cfg.Limits.Messages(),
			Environment: envDesc, Backends: backends, Prefs: &chat.FilePrefs{Path: filepath.Join(c.home, "web_chats.json")},
			Outbox: &chat.Outbox{Path: filepath.Join(c.home, "outbox_web.json")},
			Agents: savedPersonas,
		}
		if gd := c.rt.Guard(); gd != nil {
			eng.Permissions = guard.ChatPermissions{G: gd, Gateway: s.name}
		}
		if !c.yolo {
			eng.Held, eng.Destructive = &chat.HeldStore{Path: filepath.Join(c.home, "held_web.json")}, c.rt.AsksOnlyToDestroy()
			webHub.Held = eng.Held.Has
		}
		eng.RouterSettings, eng.Learn = router.Get, learn
		eng.NewAgent = newAgent(s, webNote, eng.Selection)
		eng.Commands, eng.OnUserMessage, eng.StopBackground = attach(s, logf)
		eng.Mention = mention(s)
		zone, _ := calendarZone(c.cfg, c.getenv)
		model := c.res.Model
		srv := &web.Server{
			Hub: webHub, Auth: &web.Auth{Password: webSet.Password, Path: filepath.Join(c.home, "web_sessions.json"), Secure: webSet.Secure},
			Engine: eng, Push: push, Pause: pause, Telegram: c.rt.CanNotify(), Permissions: permissionsLabel(c.rt), PublicURL: webSet.PublicURL, Model: model, Version: version.String(), Started: time.Now(),
			Sources: webSources(c.rt, zone, webLinks(c.cfg, c.rt, model, c.getenv, webSet.PublicURL)), Logf: logf, TrustProxy: webSet.Secure,
			ConfigPath: config.Path(c.home, c.getenv),
			Cfg:        c.cfg,
			ApplyRules: applyRules(c.rt),
			Mailbox:    c.rt.Mail(), Calendars: c.rt.Calendars(), X: c.rt.X(), Getenv: c.getenv,
			Notes: c.rt.Notes(), Notices: notices, Env: c.rt.Env(), Browsers: c.rt.Browsers, Phone: c.rt.Phone(), Health: c.health, Learn: learn, Router: router, Evals: evalStore, Triggers: triggers, Docs: docIndex, DocFolders: docFolders,
			ReceiptsPath: filepath.Join(c.home, "computer_receipts.json"),
			AGUIKey:      webSet.AGUIKey,
			Runs:         runs,
			Cards:        c.rt.Cards(),
			Projects:     c.rt.Projects(),
			Staffing:     c.rt.Staffing(),
			ProjectsKick: func() { go days.poke() },
			Usage:        c.ledger,
			Spend:        c.spend,
			Home:         c.home,
			Rec:          &routine.Recorder{},
			Agents:       agents,
			Routines:     routines,
		}
		if waHandler != nil || tmHandler != nil {
			srv.Public = map[string]http.Handler{}
			if waHandler != nil {
				srv.Public[whatsAppPath] = waHandler
			}
			if tmHandler != nil {
				srv.Public[teamsPath] = tmHandler
			}
		}
		// The memory review runs on the web server's own clock and from Settings, on the cheap model routine work uses.
		reviewer := newMemoryReviewer(c.rt, backends, c.cfg.RoutineProfileName, logf)
		reviewer.styleOn = func() bool { return c.cfg.Email.LearnStyle }
		srv.Sources.ConsolidateMemory = reviewer.Run
		srv.Sources.LearnStyle = reviewer.LearnStyle
		if webSet.AGUIKey != "" {
			logf("web: AG-UI clients may connect at /api/agui with TALARIA_AGUI_KEY as a bearer token")
			logf("web: OpenAI-style clients may use /v1 with the same key (chat completions go to the web conversation)")
		}
		if gd := c.rt.Guard(); gd != nil {
			srv.Scrub = gd.For("web", s.name, web.ChatID).Scrub
		}
		// Finished background tasks, and running one again: the scheduler is this service's own, made by attach above.
		reviewed := newReviewedSet(filepath.Join(c.home, "web_reviewed.json"))
		srv.Sources.Tasks = func() []web.TaskInfo {
			var out []web.TaskInfo
			for _, d := range c.rt.Cron.DoneTasks(s.name, web.ChatID) {
				out = append(out, web.TaskInfo{ID: d.Job.ID, Name: tidy(d.Job.Name, 80, "(task)"), Status: tidy(d.Status, 160, ""), Failed: d.Failed(), At: d.At, Reviewed: reviewed.Has(d.Job.ID)})
			}
			return out
		}
		srv.Sources.ReviewTask = reviewed.Add
		srv.Sources.PruneHistory = c.rt.PruneHistory
		srv.Hooks = &webhook.Store{Path: filepath.Join(c.home, "webhooks.json")}
		srv.Sources.Webhook = func(h webhook.Hook, prompt string) error {
			// A task like any other (it shows under Tasks, and the limit on how many run at once applies), but its prompt came
			// from outside, so it is marked, and it cannot use anything that asks first: nobody is there to answer.
			_, err := cron.StartTask(c.rt.Cron, s.sched, cron.Job{Name: tidy("Webhook: "+h.Name, 60, "Webhook"), Prompt: prompt, Gateway: s.name, ChatID: web.ChatID,
				Agent: h.Agent, Profile: h.Profile, Untrusted: true})
			return err
		}
		digestSrc.waiting = func() (int, int) {
			review := 0
			for _, d := range c.rt.Cron.DoneTasks(s.name, web.ChatID) {
				if !reviewed.Has(d.Job.ID) {
					review++
				}
			}
			return eng.Held.Count(), review
		}
		srv.Sources.Digest, srv.Sources.SetDigest = webDigest(c.rt.Cron, zone), setDigest(c.rt.Cron, zone)
		srv.Sources.DigestNow = func(span time.Duration) string {
			now := time.Now()
			return digestSrc.build(now.Add(-span), now).Text
		}
		if ideas := c.rt.Ideas(); ideas != nil {
			srv.Sources.Suggestions, srv.Sources.StartSuggestion, srv.Sources.HideSuggestion = webSuggestions(ideas, c.rt.Cron, func() cron.Control { return s.sched })
		}
		srv.Sources.Brief, srv.Sources.SetBrief = webBrief(c.rt.Cron, zone), setBrief(c.rt.Cron, zone)
		srv.Sources.Recipes = webRecipes(c.rt, c.rt.Cron, zone, func() cron.Control { return s.sched })
		srv.Sources.Routines = webRoutineHooks(c.rt, routines, c.rt.Cron, zone, func() *cron.Scheduler { return s.sched })
		srv.Sources.Runs = webRunHooks(c.rt, runs, c.rt.Cron, func() *cron.Scheduler { return s.sched })
		srv.Sources.Board = &web.BoardHooks{
			Kick:  func() { board.Sweep(s.name, s.sched) },
			Stop:  func(chatID int64, job string) bool { return s.sched != nil && s.sched.Cancel(s.name, chatID, job) },
			Holds: func(chatID int64, cards []kanban.Card) map[string]string { return board.Holds(s.name, chatID, cards) },
		}
		srv.Sources.RetryTask = func(id string) error {
			_, err := cron.RetryChatTask(c.rt.Cron, s.sched, s.name, web.ChatID, id)
			return err
		}
		if convos, err := web.OpenConvos(filepath.Join(c.home, "web_chats.json")); err != nil {
			logf("web: kept conversations did not open: %v", err)
		} else {
			srv.Convos = convos
			webHub.OnChange = srv.SaveActive
		}
		s.run = func(ctx context.Context) error {
			eng.Start(ctx)
			defer eng.Wait(5 * time.Second)
			srv.AdoptActiveConversation()
			return srv.Serve(ctx, webSet.Listen)
		}
		s.send = eng.Send
		s.selection = eng.Selection
		logf("web: the app is on %s (public address %s), signing in with TALARIA_WEB_PASSWORD", webSet.Listen, orNotSet(webSet.PublicURL))
		if webSet.PublicURL == "" {
			logf("web: TALARIA_WEB_PUBLIC_URL is not set: phones need an https address to install the app and get notifications")
		}
		services = append(services, s)
	}
	if webHub != nil {
		defer webHub.Close()
	}

	if c.yolo {
		logf("WARNING: -yolo is on, so allowed users can run shell commands without approval.")
	}
	for _, s := range services {
		if s.envs != nil {
			logf("%s: chats may switch environments among: %s (default %s)", s.name, strings.Join(s.envs.Names, ", "), c.defEnv)
			if c.yolo && slices.Contains(s.envs.Names, execenv.LocalName) && c.defEnv != execenv.LocalName {
				logf("WARNING: -yolo is on and %s chats may switch to %q, which runs commands on this machine with no approval", s.name, execenv.LocalName)
			}
		}
	}

	// Run every service, and the scheduler for each, until the first of them
	// fails for good (a rejected token) or the gateway is stopped.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	fail := func(name string, err error) {
		if err == nil || errors.Is(err, context.Canceled) {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", name, err)
		}
		mu.Unlock()
		cancel()
	}
	metrics.Set("talaria_build_info", 1, "version", version.String())
	opsAddr, opsToken, err := opsSettings(c.cfg, c.getenv)
	if err != nil {
		return err
	}
	if opsAddr != "" {
		var names []string
		for _, s := range services {
			names = append(names, s.name)
		}
		srv := &ops.Server{Addr: opsAddr, Token: opsToken,
			Status: func() map[string]any { return map[string]any{"gateways": names} }}
		if err := srv.Validate(); err != nil {
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fail("ops", srv.Run(ctx, logf))
		}()
	}
	for _, s := range services {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fail(s.name, s.run(ctx))
		}()

		// Scheduled jobs run only while the gateway does, and only with an allowlist.
		if len(s.allowed) == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.sched.Run(ctx)
		}()
	}
	wg.Wait()
	return firstErr
}

// sharedWarning says what is shared when more than one person is allowed in. Talaria is one
// person's agent: chats are kept apart, but what the agent knows and holds is not.
func sharedWarning(allowed int, say func(string)) {
	if allowed > 1 {
		say(sharedNote)
	}
}

const sharedNote = "warning: more than one person is allowed in. Their conversations and history are kept apart, but everything else is shared: " +
	"the agent's notes and skills, the saved logins and connected accounts (anyone allowed in can have the agent use them), the files and the " +
	"workspace, and the model account's spending. Only allow people you would give all of that to."

// namedAgents offers the saved agents to delegation, read afresh each time so one added or removed in the app counts at once.
func namedAgents(store *persona.Store) func() []subagent.Named {
	return func() []subagent.Named {
		var out []subagent.Named
		for _, a := range store.List() {
			out = append(out, subagent.Named{Name: a.Name, About: a.About(), Instructions: a.Instructions, Profile: a.Profile, ReadOnly: a.ReadOnly, Scopes: a.Scopes})
		}
		return out
	}
}

// helperModels offers every profile that can be used right now to subagents, so the main agent can hand a plain
// lookup to a cheap model and a hard problem to a strong one. A profile that cannot be opened (no key) is left out.
func helperModels(b *chat.Backends, note func(string) string) func() []subagent.Helper {
	return func() []subagent.Helper {
		var out []subagent.Helper
		names := b.Names
		if b.List != nil {
			names = b.List()
		}
		for _, name := range names {
			be, err := b.Open(name)
			if err != nil {
				continue
			}
			out = append(out, subagent.Helper{
				Name: name, Desc: be.Desc + note(name), Best: be.Best,
				Open: func() (provider.Provider, string, error) {
					be, err := b.Open(name)
					return be.Provider, be.Model, err
				},
			})
		}
		if len(out) < 2 {
			return nil // one model to choose from is no choice
		}
		return out
	}
}

// modelNote is what the owner and the fallback chain have said about a profile, as a clause to add to its description:
// what it is for, and that it is not working just now.
func modelNote(cfg *config.Config, health *provider.Health, name string) string {
	out := ""
	if n := strings.TrimSpace(cfg.Profiles[name].Notes); n != "" {
		out += ". " + strings.TrimSuffix(n, ".")
	}
	if st := health.Get(name); !st.Working && time.Now().Before(st.Until) {
		out += " (NOT WORKING NOW: " + st.Reason + ")"
	}
	return out
}

// modelList is what the agent sees in model_list: every profile, what it is for, and whether it works now.
func modelList(cfg *config.Config, b *chat.Backends, health *provider.Health, ev *evals.Store) func() []app.ModelInfo {
	return func() []app.ModelInfo {
		names := b.Names
		if b.List != nil {
			names = b.List()
		}
		routine := cfg.RoutineProfileName()
		var out []app.ModelInfo
		for _, name := range names {
			p := cfg.Profiles[name]
			m := app.ModelInfo{Name: name, Type: p.Type, Model: p.Model, Notes: strings.TrimSpace(p.Notes), Best: p.BestFor,
				Default: name == b.Default, Routine: name == routine, Fallbacks: cfg.FallbackChain(name)}
			if run, ok := ev.Latest(name); ok && run.Counted > 0 {
				m.Tested = run.Line()
			}
			if be, err := b.Open(name); err != nil {
				m.Problem = err.Error()
			} else {
				m.Model, m.Vision, m.Reasoning = be.Model, be.Vision, be.Reasoning
				if st := health.Get(name); !st.Working && time.Now().Before(st.Until) {
					m.Problem = st.Reason
				}
			}
			out = append(out, m)
		}
		return out
	}
}

// permissionsLabel names which calls ask first in this run, as the config spells it.
func permissionsLabel(rt *app.Runtime) string {
	if rt.AsksOnlyToDestroy() {
		return config.PermissionsDeletesAndPosts
	}
	return config.PermissionsStrict
}

// teamsPath is where the web app serves the messaging endpoint Microsoft calls with Teams messages.
const teamsPath = "/teams/messages"

// whatsAppPath is where the web app serves the webhook Meta calls with WhatsApp messages.
const whatsAppPath = "/whatsapp/webhook"

// whatsAppMissing lists what WhatsApp needs besides its access token: the phone number ID, the app secret that proves
// a call came from Meta, the verify token Meta checks the address with, and the web app that serves the webhook.
func whatsAppMissing(cfg *config.Config, getenv func(string) string, webOn bool) []string {
	var missing []string
	if cfg.WhatsAppPhoneID(getenv) == "" {
		missing = append(missing, "TALARIA_WHATSAPP_PHONE_ID (the phone number ID from Meta's API setup page)")
	}
	if cfg.WhatsAppAppSecret(getenv) == "" {
		missing = append(missing, "TALARIA_WHATSAPP_APP_SECRET (the app secret, which proves a call came from Meta)")
	}
	if cfg.WhatsAppVerifyToken(getenv) == "" {
		missing = append(missing, "TALARIA_WHATSAPP_VERIFY_TOKEN (any string you choose, entered in Meta's webhook setup too)")
	}
	if !webOn {
		missing = append(missing, "the web app (TALARIA_WEB_PASSWORD), because Meta delivers messages by calling it on a public https address")
	}
	return missing
}

// offDuty says why a project's staff member does no card just now: it is paused, or outside its working hours (and
// when they next start), or "" when it is at work.
func offDuty(a persona.Agent, h persona.Hours, now time.Time) string {
	if a.Paused {
		return a.Name + " is paused; its cards start when you resume it"
	}
	if h.Within(now) {
		return ""
	}
	next := h.Next(now)
	if next.IsZero() {
		return fmt.Sprintf("%s works %s, and its hours never start; change them on the Team tab", a.Name, h)
	}
	when := "at " + next.Format("15:04")
	switch y, m, d := now.Date(); {
	case next.Year() == y && next.Month() == m && next.Day() == d:
	case next.Sub(time.Date(y, m, d, 0, 0, 0, 0, now.Location())) < 48*time.Hour:
		when = "tomorrow " + when
	default:
		when = "on " + next.Format("Monday") + " " + when
	}
	return fmt.Sprintf("%s works %s, so it starts %s", a.Name, h, when)
}
