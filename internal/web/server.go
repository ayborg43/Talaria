package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"talaria/internal/persona"
	phonelink "talaria/internal/phone"
	"talaria/internal/routine"
	"talaria/internal/runlog"
	"time"

	"cmp"
	"slices"
	"talaria/internal/browser"
	"talaria/internal/calendar"
	"talaria/internal/config"
	"talaria/internal/execenv"
	"talaria/internal/files"
	"talaria/internal/kanban"
	"talaria/internal/memory"
	"talaria/internal/project"
	"talaria/internal/vault"

	"talaria/internal/docsearch"
	"talaria/internal/evals"
	"talaria/internal/gateway/chat"
	"talaria/internal/mailbox"
	"talaria/internal/provider"
	"talaria/internal/routing"
	"talaria/internal/trigger"
	"talaria/internal/usage"
	"talaria/internal/webhook"
	"talaria/internal/x"
)

//go:embed static
var staticFS embed.FS

const (
	maxBody    = 64 << 10
	maxMessage = 8000
)

// AgendaItem is one event, for the Today screen.
type AgendaItem struct {
	Title    string    `json:"title"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	AllDay   bool      `json:"allDay"`
	Where    string    `json:"where,omitempty"`
	Calendar string    `json:"calendar,omitempty"`
}

// MailItem is one message, for the Today screen.
type MailItem struct {
	ID      uint32    `json:"id"`
	From    string    `json:"from"`
	Subject string    `json:"subject"`
	At      time.Time `json:"at"`
	Unread  bool      `json:"unread"`
	// Needs says the message needs the user, and Why says in a sentence why it does or does not.
	Needs bool   `json:"needs,omitempty"`
	Why   string `json:"why,omitempty"`
}

// JobInfo is something Talaria does on its own: a goal, a watch or a scheduled reminder.
type JobInfo struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // GOAL, WATCH, TIME
	Title string `json:"title"`
	Sub   string `json:"sub"`
	State string `json:"state"`
}

// LinkInfo is something Talaria is connected to.
type LinkInfo struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	Tag    string `json:"tag"`
}

// Sources is where the Today and Control screens get what they show. Any may be nil.
type Sources struct {
	Agenda func(ctx context.Context) (items []AgendaItem, note string, err error)
	Mail   func(ctx context.Context) (unread int, items []MailItem, err error)
	Jobs   func() []JobInfo
	// JobAction pauses, resumes or removes one standing job (kind GOAL, WATCH or TIME).
	JobAction func(kind, id, action string) error
	Links     func() []LinkInfo
	// Tasks lists the background tasks that have ended lately, and RetryTask starts one of them again as it was.
	Tasks     func() []TaskInfo
	RetryTask func(id string) error
	// Suggestions lists what the agent has proposed (newest first), StartSuggestion starts one as a background
	// task and returns its name, and HideSuggestion dismisses one for good. Nil leaves suggestions out.
	Suggestions     func() []SuggestionInfo
	StartSuggestion func(id string) (string, error)
	HideSuggestion  func(id string) error
	// ReviewTask checks a finished task off, so the Tasks screen files it under Resolved.
	ReviewTask func(id string) error
	// Recipes connects the ready-made recipes to the jobs and watches they create. Nil leaves recipes out.
	Recipes *RecipeHooks
	// Brief says whether the morning brief is on and when, and SetBrief turns it on or off at a time of day
	// ("07:30", in Zone). Nil leaves the brief out of the app.
	Brief    func() BriefInfo
	SetBrief func(enabled bool, at string) error
	// Digest says whether the "while you were away" digest is scheduled, SetDigest turns it on (daily, or weekly on
	// Mondays) at a time of day or off, and DigestNow writes one for the last stretch of time. Nil leaves it out.
	Digest    func() DigestInfo
	SetDigest func(enabled bool, at string, weekly bool) error
	DigestNow func(span time.Duration) string
	// Webhook starts the background task a webhook that was called describes, with the prompt already written. It
	// returns an error for which cron.IsBusy is true when the chat has as many tasks going as it may.
	Webhook func(h webhook.Hook, prompt string) error
	// PruneHistory forgets the searchable history older than a time and says how many messages went. Nil leaves that setting out.
	PruneHistory func(before time.Time) (int, error)
	// ConsolidateMemory reads the conversations since the last review and updates the notes. It is run by the
	// server on its own and from Settings; nil leaves the pass out.
	ConsolidateMemory func(ctx context.Context, force bool) (memory.Consolidation, error)
	// LearnStyle reads the Sent folder and keeps a description of how the person writes, returning how many sent
	// messages it drew on. It is only asked for by the person, in Settings; nil leaves the writing style out.
	LearnStyle func(ctx context.Context) (string, int, error)
	// Runs connects the Activity view to steering a running task and following up a finished one. Nil leaves
	// those out; the record itself is Server.Runs.
	Runs *RunHooks
	// Routines connects saved routines to the scheduler. Nil leaves running and scheduling out.
	Routines *RoutineHooks
	// Board connects the board's cards to what starts and stops them. Nil leaves starting to the scheduler's next
	// look and stopping out; the cards themselves are Server.Cards.
	Board *BoardHooks
	// Zone is the time zone the person lives in.
	Zone *time.Location
}

// Pauser holds and releases everything Talaria does on its own.
type Pauser interface {
	Paused() bool
	SetPaused(bool) error
}

// Server is the web app's HTTP side.
type Server struct {
	Hub     *Hub
	Auth    *Auth
	Engine  *chat.Engine
	Push    *Pusher
	Sources Sources
	// Runs is the record of what each background run did, for the Activity view. Nil leaves Activity out.
	Runs *runlog.Log
	// Cards is the board of work lined up for the agent, as the Tasks screen shows it. Nil leaves the board out.
	Cards *kanban.Store
	// Projects keeps the user's projects, each with its own board. Nil leaves projects out.
	Projects *project.Store
	// Staffing proposes and hires projects' staff; nil leaves projects without staff.
	Staffing *project.Staffing
	// ProjectsKick looks at once for allowed requests to carry out; nil leaves them to the next minute's look.
	ProjectsKick func()
	// Rec and Routines record what the user does by hand in the agent's browser, and keep the routines made from it.
	// Nil leaves routines out.
	Rec      *routine.Recorder
	Routines *routine.Store
	// liveFor, if set, finds the tab a live view drives; tests use it to drive a stand-in.
	liveFor func(id string) liveTab
	// Agents are the named agents; with Convos they let a conversation be with one. Nil leaves them out.
	Agents    *persona.Store
	Pause     Pauser
	PublicURL string // https://talaria.example.com: where people reach it, for the origin check
	Model     string
	Version   string
	// Telegram says the agent can message the user on Telegram, so the page offers to send a result there.
	Telegram bool
	// Permissions is which calls ask first in this run: config.PermissionsDeletesAndPosts or config.PermissionsStrict.
	Permissions string
	Started     time.Time
	Logf        func(string, ...any)
	// TrustProxy says the address of a request is the last one a front proxy put in X-Forwarded-For.
	TrustProxy bool

	// ApplyRules puts a new set of permission rules in force while Talaria runs, and says if one is wrong. Nil
	// means the rules are only read at start, and a change needs a restart.
	ApplyRules func(rules map[string]string) error

	ConfigPath string
	Cfg        *config.Config
	// Home is the state directory, for the backup and restore the app offers. Empty leaves them out.
	Home string
	// Mailbox and Calendars are the live services Settings manages; nil when
	// not set up. Getenv reads the environment for what Settings leaves empty.
	Mailbox   *mailbox.Service
	Calendars *calendar.Service
	X         *x.Service
	Getenv    func(string) string
	// Convos keeps every conversation of this chat: the page shows the
	// active one and can go back to any of them. Nil keeps one thread only.
	Convos *Convos
	// Files keeps uploads from the page and PDFs the agent makes, served back
	// as downloads. Nil uses a store next to the config file.
	Files *files.Store

	// Notes is the user's profile and the agent's notes, shown and edited under Settings. Nil hides them.
	Notes *memory.Notes
	// Notices keeps what was sent as a notification, to be read in the app. Nil keeps none.
	Notices *Notices
	// Env is the agent's computer as the Computer screen works it: only one
	// apart from this machine is ever offered (see computer). Scrub removes
	// known secrets from what a command prints, and ReceiptsPath is where the
	// last commands are kept.
	Env          execenv.Env
	Scrub        func(string) string
	ReceiptsPath string
	// AGUIKey, if set, lets a client that is not this page hold the conversation over the AG-UI protocol, with
	// the key as a bearer token. Empty leaves that door to the signed-in page alone.
	AGUIKey string
	// Browsers lists the browsers the agent has started, for taking control of a tab. Nil offers none.
	Browsers func() []*browser.Manager
	// Evals is the person's own test questions and how each model did on them. Nil leaves them out.
	Evals   *evals.Store
	evalRun evalState

	cidMu sync.Mutex
	cids  []string // the ids of the last messages sent from a phone, so a resend is not a second message

	// Triggers is what the phone has been asked to report and what to do about it. Nil leaves them out.
	Triggers *trigger.Store

	// Docs is the search over the person's own files and notes, and DocFolders the folders it covers. Nil leaves them out.
	Docs       *docsearch.Index
	DocFolders *docsearch.Folders

	// Learn is what has been learned about which model suits which kind of message, from how replies were received. Router
	// holds the choices that steer it. Nil leaves learning out.
	Learn  *routing.Store
	Router *chat.RouterBox
	// Health is what the fallback chains have learned about each model, for Settings. Nil shows none.
	Health *provider.Health
	// Phone is the link to the user's phone, which the agent's phone tools use. Nil leaves the door shut.
	Phone *phonelink.Hub
	// Hooks is the inbound webhooks, and Sources.Webhook starts the task one of them describes. Nil leaves them out.
	Hooks *webhook.Store
	// Public are handlers served at exact paths with no sign-in, for a service that calls this address itself (WhatsApp's
	// webhook). Each must check who is calling: the web password does not protect them.
	Public    map[string]http.Handler
	hookFails failWindow
	retention retentionState
	// restoreBusy admits one backup upload at a time; restoreSeen remembers what the waiting one holds.
	restoreBusy sync.Mutex
	restoreSeen restoreCache
	// Usage is what the models were asked and what that cost. Nil leaves the usage screen out.
	Usage *usage.Ledger
	// Spend is the spending limit's state, shown with the usage. Nil leaves it out.
	Spend *usage.Cap

	voiceMu sync.Mutex
	voice   voiceLimiter

	// compatGate admits one OpenAI-style request at a time (see compat.go).
	compatGate sync.Mutex

	speakMu  sync.Mutex
	speakLim speakLimiter

	receiptMu sync.Mutex
	cacheMu   sync.Mutex
	todayAt   time.Time
	todayJSON []byte
}

func (s *Server) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf(f, a...)
	}
}

func (s *Server) origin() string {
	u, err := url.Parse(s.PublicURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Handler is everything the web app serves.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /talaria.apk", s.androidApp)
	mux.HandleFunc("GET /api/app", s.androidVersion)
	mux.Handle("GET /", s.static())

	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.authed(s.logout))
	mux.HandleFunc("GET /api/state", s.authed(s.state))
	mux.HandleFunc("GET /api/settings", s.authed(s.settingsGet))
	mux.HandleFunc("POST /api/settings", s.authed(s.settingsPost))
	mux.HandleFunc("GET /api/events", s.authed(s.events))
	mux.HandleFunc("POST /api/send", s.authed(s.send))
	mux.HandleFunc("POST /api/approve", s.authed(s.approve))
	mux.HandleFunc("GET /api/chats", s.authed(s.chats))
	mux.HandleFunc("POST /api/chats", s.authed(s.switchChat))
	mux.HandleFunc("POST /api/presence", s.authed(s.presence))
	mux.HandleFunc("POST /api/files", s.authed(s.upload))
	mux.HandleFunc("GET /api/files", s.authed(s.filesList))
	mux.HandleFunc("GET /api/files/{id}", s.authed(s.download))
	mux.HandleFunc("GET /api/today", s.authed(s.today))
	mux.HandleFunc("GET /api/agents", s.authed(s.agents))
	mux.HandleFunc("GET /api/control", s.authed(s.control))
	mux.HandleFunc("POST /api/pause", s.authed(s.pause))
	mux.HandleFunc("POST /api/jobs", s.authed(s.jobAction))
	mux.HandleFunc("GET /api/files/{id}/form", s.authed(s.formGet))
	mux.HandleFunc("POST /api/files/{id}/form", s.authed(s.formFill))
	mux.HandleFunc("GET /api/profile", s.authed(s.profileGet))
	mux.HandleFunc("POST /api/profile", s.authed(s.profilePost))
	mux.HandleFunc("GET /api/notices", s.authed(s.noticesGet))
	mux.HandleFunc("POST /api/notices", s.authed(s.noticesPost))
	mux.HandleFunc("POST /api/tasks", s.authed(s.taskAction))
	mux.HandleFunc("POST /api/setup/check", s.authed(s.setupCheck))
	mux.HandleFunc("POST /api/handoff", s.authed(s.handoffPost))
	mux.HandleFunc("GET /api/rules", s.authed(s.rulesGet))
	mux.HandleFunc("POST /api/rules", s.authed(s.rulesPost))
	mux.HandleFunc("GET /api/voice", s.authed(s.voiceGet))
	mux.HandleFunc("POST /api/voice", s.authed(s.voicePost))
	mux.HandleFunc("POST /api/voice/test", s.authed(s.voiceTest))
	mux.HandleFunc("POST /api/transcribe", s.authed(s.transcribe))
	mux.HandleFunc("GET /api/speak", s.authed(s.speakGet))
	mux.HandleFunc("POST /api/speak", s.authed(s.speakPost))
	mux.HandleFunc("POST /api/speak/test", s.authed(s.speakTest))
	mux.HandleFunc("POST /api/speak/say", s.authed(s.speakSay))
	mux.HandleFunc("GET /api/recipes", s.authed(s.recipesGet))
	mux.HandleFunc("POST /api/recipes", s.authed(s.recipesPost))
	mux.HandleFunc("GET /api/suggestions", s.authed(s.suggestionsGet))
	mux.HandleFunc("POST /api/suggestions", s.authed(s.suggestionsPost))
	mux.HandleFunc("GET /api/personas", s.authed(s.personasGet))
	mux.HandleFunc("POST /api/personas", s.authed(s.personasPost))
	mux.HandleFunc("GET /api/agent-file", s.authed(s.agentFileGet))
	mux.HandleFunc("POST /api/agent-file", s.authed(s.agentFilePost))
	mux.HandleFunc("GET /api/routines", s.authed(s.routinesGet))
	mux.HandleFunc("POST /api/routines", s.authed(s.routinesPost))
	mux.HandleFunc("GET /api/board", s.authed(s.boardGet))
	mux.HandleFunc("POST /api/board", s.authed(s.boardPost))
	mux.HandleFunc("GET /api/projects", s.authed(s.projectsGet))
	mux.HandleFunc("GET /api/projects/{id}", s.authed(s.projectGet))
	mux.HandleFunc("POST /api/projects", s.authed(s.projectsPost))
	mux.HandleFunc("GET /api/projects/{id}/export", s.authed(s.projectExport))
	mux.HandleFunc("GET /api/projects/{id}/chat", s.authed(s.projectChat))
	mux.HandleFunc("POST /api/projects/import", s.authed(s.projectImport))
	mux.HandleFunc("GET /api/runs", s.authed(s.runsGet))
	mux.HandleFunc("GET /api/runs/{id}", s.authed(s.runGet))
	mux.HandleFunc("POST /api/runs/{id}/steer", s.authed(s.runSteer))
	mux.HandleFunc("POST /api/runs/{id}/stop", s.authed(s.runStop))
	mux.HandleFunc("GET /api/brief", s.authed(s.briefGet))
	mux.HandleFunc("POST /api/brief", s.authed(s.briefPost))
	mux.HandleFunc("GET /api/computer", s.authed(s.computerGet))
	mux.HandleFunc("POST /api/computer/run", s.authed(s.computerRun))
	mux.HandleFunc("GET /api/computer/files", s.authed(s.computerFiles))
	mux.HandleFunc("GET /api/computer/file", s.authed(s.computerFileGet))
	mux.HandleFunc("POST /api/computer/file", s.authed(s.computerFilePost))
	mux.HandleFunc("POST /api/computer/transfer", s.authed(s.computerTransfer))
	mux.HandleFunc("GET /api/browser", s.authed(s.browserTabs))
	mux.HandleFunc("GET /api/browser/shot", s.authed(s.browserShot))
	mux.HandleFunc("GET /api/triggers", s.authed(s.triggersGet))
	mux.HandleFunc("POST /api/triggers", s.authed(s.triggersPost))
	mux.HandleFunc("GET /api/docs", s.authed(s.docsGet))
	mux.HandleFunc("POST /api/docs", s.authed(s.docsPost))
	mux.HandleFunc("GET /api/evals", s.authed(s.evalsGet))
	mux.HandleFunc("POST /api/evals", s.authed(s.evalsPost))
	mux.HandleFunc("POST /api/feedback", s.authed(s.feedback))
	mux.HandleFunc("POST /api/retry", s.authed(s.retry))
	mux.HandleFunc("GET /api/routing", s.authed(s.routingGet))
	mux.HandleFunc("POST /api/routing", s.authed(s.routingPost))
	for path, h := range s.Public { // GET and POST only: a verification and a delivery, and a method-less path would clash with "GET /"
		mux.Handle("GET "+path, h)
		mux.Handle("POST "+path, h)
	}
	mux.HandleFunc("POST /hooks/{id}", s.hookCall)
	mux.HandleFunc("POST /hooks/{id}/{secret}", s.hookCall)
	mux.HandleFunc("GET /api/webhooks", s.authed(s.hooksGet))
	mux.HandleFunc("POST /api/webhooks", s.authed(s.hooksPost))
	mux.HandleFunc("GET /api/trajectories", s.authed(s.trajectoriesGet))
	mux.HandleFunc("GET /api/backup", s.authed(s.backupGet))
	mux.HandleFunc("GET /api/restore", s.authed(s.restoreGet))
	mux.HandleFunc("POST /api/restore", s.authed(s.restorePost))
	mux.HandleFunc("GET /api/retention", s.authed(s.retentionGet))
	mux.HandleFunc("POST /api/retention", s.authed(s.retentionPost))
	mux.HandleFunc("GET /api/digest", s.authed(s.digestGet))
	mux.HandleFunc("POST /api/digest", s.authed(s.digestPost))
	mux.HandleFunc("GET /api/usage", s.authed(s.usageGet))
	mux.HandleFunc("POST /api/usage", s.authed(s.usagePost))
	mux.HandleFunc("POST /api/usage/limits", s.authed(s.usageLimitsPost))
	mux.HandleFunc("POST /api/usage/parallel", s.authed(s.usageParallelPost))
	mux.HandleFunc("GET /api/phone", s.authed(s.phoneStatus))
	mux.HandleFunc("POST /api/memory/consolidate", s.authed(s.memoryConsolidate))
	mux.HandleFunc("GET /api/phone/link", s.authed(s.phoneLink))
	mux.HandleFunc("GET /api/browser/live", s.authed(s.browserLive))
	mux.HandleFunc("GET /api/browser/stream", s.authed(s.browserStream))
	mux.HandleFunc("POST /api/browser/act", s.authed(s.browserAct))
	// The AG-UI door checks its own key: a client that is not this page has no session to show.
	mux.HandleFunc("GET /v1/models", s.compatModels)
	mux.HandleFunc("POST /v1/chat/completions", s.compatChat)
	mux.HandleFunc("POST /api/agui", s.agui)
	mux.HandleFunc("POST /api/agui/approve", s.aguiApprove)
	mux.HandleFunc("GET /api/push/key", s.authed(s.pushKey))
	mux.HandleFunc("POST /api/push/subscribe", s.authed(s.pushSubscribe))
	mux.HandleFunc("POST /api/push/unsubscribe", s.authed(s.pushUnsubscribe))
	return s.headers(mux)
}

// Serve listens until ctx ends.
func (s *Server) Serve(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		// No write timeout: the event stream stays open for as long as the page does.
	}
	go func() {
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(sh)
	}()
	s.purgeFiles()
	go s.sweepFiles(ctx)
	go s.sweepChatsLoop(ctx)
	s.logf("web: serving the app on %s", ln.Addr())
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return ctx.Err()
}

// headers puts the protections on every response. A panic in a handler is
// recovered here and answered as a JSON 500, so one bad request cannot drop
// the connection without an answer.
func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.logf("web: handler panic on %s %s: %v", r.Method, safePath(r.URL.Path), v)
				fail(w, http.StatusInternalServerError, "something went wrong on the server")
			}
		}()
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; font-src 'self'; connect-src 'self' "+wsSources(r)+"; manifest-src 'self'; worker-src 'self'; frame-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), payment=(), microphone=(self)")
		if s.Auth != nil && s.Auth.Secure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) static() http.Handler {
	sub, _ := fs.Sub(staticFS, "static")
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/" || path == "/index.html":
			r.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
		case path == "/sw.js":
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Service-Worker-Allowed", "/")
		case strings.HasPrefix(path, "/fonts/") || strings.HasPrefix(path, "/icons/"):
			w.Header().Set("Cache-Control", "public, max-age=604800")
		default:
			w.Header().Set("Cache-Control", "no-cache")
		}
		if path == "/manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		files.ServeHTTP(w, r)
	})
}

// androidApp hands out the Android build that ships inside this binary, so a phone can install it from the same
// address it opens in a browser. It needs no session: installing the app is how a new phone gets one.
func (s *Server) androidApp(w http.ResponseWriter, r *http.Request) {
	b, err := staticFS.ReadFile("static/talaria.apk")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.android.package-archive")
	h.Set("Content-Disposition", `attachment; filename="Talaria.apk"`)
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(b)
}

// androidVersion says which version of the Android app this binary hands out, so an installed app can offer the update.
// Like the app itself it needs no session, and it says nothing but the version.
func (s *Server) androidVersion(w http.ResponseWriter, r *http.Request) {
	b, err := staticFS.ReadFile("static/talaria.apk.json")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var v struct {
		Code int    `json:"version_code"`
		Name string `json:"version_name"`
	}
	if json.Unmarshal(b, &v) != nil || v.Code <= 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{"version_code": v.Code, "version_name": v.Name, "url": "/talaria.apk"})
}

// ---- helpers ----

func (s *Server) ip(r *http.Request) string {
	if s.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "that request could not be read")
		return false
	}
	return true
}

// authed is a handler that needs a signed-in person, and, when it changes anything, a request from this app.
func (s *Server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !SameOrigin(r, s.origin()) {
			fail(w, http.StatusForbidden, "that request did not come from the app")
			return
		}
		if !s.Auth.Valid(r) {
			fail(w, http.StatusUnauthorized, "sign in first")
			return
		}
		next(w, r)
	}
}

// ---- sign in ----

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r, s.origin()) {
		fail(w, http.StatusForbidden, "that request did not come from the app")
		return
	}
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	token, err := s.Auth.Login(s.ip(r), in.Password)
	var locked LockedError
	switch {
	case errors.As(err, &locked):
		w.Header().Set("Retry-After", strconv.Itoa(int(locked.RetryAfter.Seconds())+1))
		fail(w, http.StatusTooManyRequests, err.Error())
	case err != nil:
		s.logf("web: a wrong password from %s", s.ip(r))
		fail(w, http.StatusUnauthorized, "That password is not right.")
	default:
		http.SetCookie(w, s.Auth.Cookie(token))
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.Auth.Logout(r)
	http.SetCookie(w, s.Auth.Cookie(""))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- conversation ----

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	msgs, seq, epoch, running := s.Hub.Snapshot()
	paused := s.Pause != nil && s.Pause.Paused()
	out := map[string]any{"messages": msgs, "seq": seq, "epoch": epoch, "running": running, "agents": s.Hub.Workers(), "model": s.activeModel(), "version": s.Version, "paused": paused, "zone": s.zone().String(), "telegram": s.Telegram}
	if s.Notes != nil { // the name and avatar the page shows; the tone is for the agent alone
		p := s.Notes.Profile()
		out["profile"] = map[string]any{"name": p.Name, "avatar": p.Avatar, "theme": p.Theme, "onboarded": p.Onboarded}
	}
	if l := s.suggestions(); len(l) > 0 { // the newest suggestion waits above the message box, with Start and Hide
		out["suggestion"] = l[0]
	}
	if s.Convos != nil { // a side chat says what it was opened beside, so the page can say where "back" goes
		out["side"] = s.Convos.SideOf()
		if title, icon, color, purpose, ok := s.Convos.ActiveChannel(); ok {
			ch := map[string]string{"title": title, "icon": icon, "color": color, "purpose": purpose}
			if id := s.Convos.ActiveAgent(); id != "" && s.Agents != nil {
				if a, ok := s.Agents.Own(id); ok {
					ch["agent"] = a.Name
					ch["agent_id"] = a.ID // the page draws the agent's face from it
					if a.ReadOnly {
						ch["read_only"] = "1"
					}
				}
			}
			out["channel"] = ch
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// activeModel is the model this chat is talking to: what answered last, or
// its chosen profile's, or the server's when switching is not set up or the
// choice cannot be used.
func (s *Server) activeModel() string {
	if m := s.Hub.Model(); m != "" {
		return m
	}
	if s.Engine != nil && s.Engine.Backends != nil {
		if be, err := s.Engine.Backends.Open(s.Engine.ActiveProfile(ChatID)); err == nil && be.Model != "" {
			return be.Model
		}
	}
	return s.Model
}

// ---- settings ----

// settingsView is what the settings page shows: everything except actual API keys.
type settingsView struct {
	DefaultProfile string            `json:"default_profile"`
	ActiveProfile  string            `json:"active_profile"` // the profile this chat is using; "" when switching is not set up
	Profiles       []settingsProfile `json:"profiles"`
	Presets        []config.Preset   `json:"presets"`   // one-click starting points for a new profile
	Strengths      []string          `json:"strengths"` // labels a profile can claim, so the router picks it
	// FallbackOrder is the shared list of profiles tried, in order, when a model is not working.
	FallbackOrder []string           `json:"fallback_order"`
	Email         settingsEmail      `json:"email"`
	Calendars     []settingsCalendar `json:"calendars"`
	Chats         []settingsChat     `json:"chats"`           // telegram, discord, slack, whatsapp and x: status, never secrets
	HasDefaultKey bool               `json:"has_default_key"` // TALARIA_API_KEY is set
	DefaultKeyEnv string             `json:"default_key_env"`
	DefaultKeySet bool               `json:"default_key_set"`
	KeyEnvs       []string           `json:"key_envs"`
	// Permissions is which calls ask first once saved; PermissionsRunning is what is in force now (it differs until a
	// restart), and PermissionsEnv says TALARIA_PERMISSIONS overrides the file.
	Permissions        string `json:"permissions"`
	PermissionsRunning string `json:"permissions_running"`
	// RoutineProfile is the choice made for routine jobs ("" is automatic) and RoutineUsing the profile they run on now ("" is the chat's own).
	RoutineProfile      string `json:"routine_profile"`
	RoutineUsing        string `json:"routine_using"`
	PermissionsEnv      bool   `json:"permissions_env,omitempty"`
	SubagentMaxSteps    int    `json:"subagent_max_steps"`
	SubagentMaxParallel int    `json:"subagent_max_parallel"`
	FilesRetentionHours int    `json:"files_retention_hours"`
	FilesMaxTotalMB     int    `json:"files_max_total_mb"`
	// Vault is the saved logins as Settings shows them: names, kinds, sites
	// and usernames, never secrets. VaultStatus says why there is nothing to
	// show: no vault yet, or a locked one and how to unlock it.
	Vault       []settingsVault `json:"vault"`
	VaultStatus string          `json:"vault_status,omitempty"`
	VaultNone   bool            `json:"vault_none,omitempty"` // there is no vault: Settings can make one
}

// settingsEmail is the mailbox as Settings shows it: everything but the password.
type settingsEmail struct {
	Address        string `json:"address"`
	User           string `json:"user,omitempty"`
	Server         string `json:"server,omitempty"`
	HasPassword    bool   `json:"has_password"`
	PasswordSource string `json:"password_source,omitempty"` // settings or environment
	// Auth is "google" or "microsoft" when the mailbox signs in with OAuth, which is set up and signed in to where Talaria runs.
	Auth       string `json:"auth,omitempty"`
	Configured bool   `json:"configured"`
	Available  bool   `json:"available"`
	Status     string `json:"status,omitempty"`
}

// settingsCalendar is one feed as Settings shows it: never the address itself.
type settingsCalendar struct {
	Name       string `json:"name"`
	Builtin    bool   `json:"builtin,omitempty"` // Talaria's own calendar: not editable
	Source     string `json:"source,omitempty"`  // settings or environment
	HasAddress bool   `json:"has_address,omitempty"`
	Status     string `json:"status,omitempty"`
}

// settingsChat is a chat service as Settings shows it: never any token.
type settingsChat struct {
	Service   string `json:"service"` // telegram, discord, slack, whatsapp or x
	Connected bool   `json:"connected"`
	Source    string `json:"source,omitempty"` // settings or environment
	HasToken  bool   `json:"has_token,omitempty"`
}

// emailUpdate replaces the mailbox settings wholesale: empty means unset.
type emailUpdate struct {
	Address     string `json:"address,omitempty"`
	User        string `json:"user,omitempty"`
	Server      string `json:"server,omitempty"`
	Password    string `json:"password,omitempty"`
	PasswordEnv string `json:"password_env,omitempty"`
}

// calendarUpdate adds, edits or deletes one feed kept in Settings.
type calendarUpdate struct {
	Op           string `json:"op"` // add, edit or delete
	Name         string `json:"name"`
	URL          string `json:"url,omitempty"`
	AllowPrivate bool   `json:"allow_private,omitempty"`
}

// chatTokenUpdate replaces one chat service's token. It takes effect after a
// restart: the gateway signs in when it starts.
type chatTokenUpdate struct {
	Service  string `json:"service"` // telegram, discord or x
	Token    string `json:"token,omitempty"`
	TokenEnv string `json:"token_env,omitempty"`
}

// settingsVault is one saved login as Settings shows it: never the secret.
// The secret is only ever typed by the agent into a page field on one of the
// credential's sites, and only with approval.
type settingsVault struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"` // login or secret
	Username string   `json:"username,omitempty"`
	Sites    []string `json:"sites"`
}

// vaultCredentialUpdate adds, changes or deletes one saved login, or makes the vault when there is none. It takes
// effect at once: the vault file is reread whenever it changes, with no restart.
type vaultCredentialUpdate struct {
	Op       string `json:"op"`   // add, edit, delete or init
	Name     string `json:"name"` // its label; empty on add makes one from the site and username
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"` // the password, or the value for a secret; empty on edit keeps it
	Sites    string `json:"sites,omitempty"`    // comma-separated: where it may be used
}

type settingsProfile struct {
	Name       string   `json:"name"`
	Type       string   `json:"type,omitempty"`
	BaseURL    string   `json:"base_url,omitempty"`
	Region     string   `json:"region,omitempty"`
	Project    string   `json:"project,omitempty"`
	APIVersion string   `json:"api_version,omitempty"`
	Model      string   `json:"model,omitempty"`
	APIKeyEnv  string   `json:"api_key_env,omitempty"`
	HasKey     bool     `json:"has_key"` // a key is configured for this profile
	KeySource  string   `json:"key_source,omitempty"`
	Active     bool     `json:"active,omitempty"`    // this chat is using it
	Default    bool     `json:"default,omitempty"`   // chats use it until they pick another
	Available  bool     `json:"available,omitempty"` // it can be used right now
	Status     string   `json:"status,omitempty"`    // what it is, or why it cannot be used
	Best       []string `json:"best,omitempty"`      // what it is good at, for the router
	Traits     []string `json:"traits,omitempty"`    // what it can do: vision, reasoning
	Notes      string   `json:"notes,omitempty"`     // what the owner says it is for; the agent reads it
	Fallbacks  []string `json:"fallbacks,omitempty"` // this profile's own list of what to try when it is not working
	// Failing says why the model is not being used right now (a failed call moved the work on to the next one); it
	// clears by itself after a rest, or when the profile is edited. FailingHard marks one that will not clear on its own.
	Failing string `json:"failing,omitempty"`
	// Tested is how the model did on the person's own test questions the last time they were run, in a line.
	Tested      string `json:"tested,omitempty"`
	FailingHard bool   `json:"failing_hard,omitempty"`
}

func (s *Server) getenv(k string) string {
	return s.GetenvOrEmpty(k)
}

// GetenvOrEmpty reads the host environment through the wired lookup, or
// empty when no lookup is wired (tests wire config directly).
func (s *Server) GetenvOrEmpty(key string) string {
	if s.Getenv != nil {
		return s.Getenv(key)
	}
	return ""
}

// emailView describes the mailbox: everything but the password.
func (s *Server) emailView() settingsEmail {
	v := settingsEmail{}
	if s.Cfg == nil {
		return v
	}
	e := s.Cfg.Email
	v.Address, v.User, v.Server = e.Address, e.User, e.Server
	switch {
	case strings.TrimSpace(e.Password) != "":
		v.HasPassword, v.PasswordSource = true, "settings"
	case strings.TrimSpace(e.PasswordEnv) != "" && strings.TrimSpace(s.getenv(e.PasswordEnv)) != "":
		v.HasPassword, v.PasswordSource = true, "settings"
	case strings.TrimSpace(s.getenv("TALARIA_EMAIL_PASSWORD")) != "":
		v.HasPassword, v.PasswordSource = true, "environment"
	}
	addr, _, pw, srv := mailbox.Merge(e.Address, e.User, e.Password, e.PasswordEnv, e.Server, s.Getenv)
	if key := s.Cfg.EmailAuth(s.getenv); key != "" {
		return s.oauthEmailView(v, key, addr, srv)
	}
	_, _, _, problems, configured := mailbox.Resolve(addr, pw, srv)
	v.Configured = configured
	v.Available = configured && len(problems) == 0
	if len(problems) > 0 {
		v.Status = problems[0]
	} else if configured {
		v.Status = "reads " + addr
	}
	return v
}

// oauthEmailView is emailView for a mailbox that signs in with Google or Microsoft. The sign-in itself is made with
// `tal email login` where Talaria runs, so this says what is set, not whether the tokens are fresh.
func (s *Server) oauthEmailView(v settingsEmail, key, addr, srv string) settingsEmail {
	v.Auth, v.Configured, v.HasPassword, v.PasswordSource = key, true, false, ""
	p, err := mailbox.OAuthProviderFor(key, s.Cfg.EmailTenant(s.getenv))
	if err != nil {
		v.Status = err.Error()
		return v
	}
	_, _, problems, _ := mailbox.ResolveOAuth(addr, srv, p)
	switch {
	case len(problems) > 0:
		v.Status = problems[0]
	case s.Cfg.EmailClientID(s.getenv) == "":
		v.Status = "signs in with " + p.Label + ", which needs a client ID: set email.client_id (see the README)"
	case p.NeedsSecret && s.Cfg.EmailClientSecret(s.getenv) == "":
		v.Status = "signs in with " + p.Label + ", whose client has a secret: set email.client_secret_env (see the README)"
	default:
		v.Available = true
		v.Status = "reads " + addr + ", signing in with " + p.Label + ". Sign in or out with `tal email login` where Talaria runs"
	}
	return v
}

// calendarsView describes every feed: settings entries, environment entries,
// and the built-in calendar. Never any address.
func (s *Server) calendarsView() []settingsCalendar {
	if s.Cfg == nil {
		return nil
	}
	out := []settingsCalendar{{Name: calendar.LocalCalendar, Builtin: true, HasAddress: true, Status: "lives on this server"}}
	names := make([]string, 0, len(s.Cfg.Calendars))
	for n := range s.Cfg.Calendars {
		names = append(names, n)
	}
	slices.Sort(names)
	known := map[string]bool{calendar.LocalCalendar: true}
	for _, n := range names {
		c := s.Cfg.Calendars[n]
		sc := settingsCalendar{Name: n}
		switch {
		case strings.TrimSpace(c.URL) != "":
			sc.Source, sc.HasAddress, sc.Status = "settings", true, "reads when opened"
		case strings.TrimSpace(c.URLEnv) != "" && strings.TrimSpace(s.getenv(c.URLEnv)) != "":
			sc.Source, sc.HasAddress, sc.Status = "environment", true, "reads when opened"
		case strings.TrimSpace(c.URLEnv) != "":
			sc.Status = "$" + c.URLEnv + " is not set"
		default:
			sc.Status = "no address"
		}
		known[n] = true
		out = append(out, sc)
	}
	if s.Calendars != nil {
		for _, n := range s.Calendars.Names() {
			if !known[n] {
				out = append(out, settingsCalendar{Name: n, Source: "environment", HasAddress: true, Status: "reads when opened"})
			}
		}
	}
	return out
}

// chatsView describes the chat services: status, never any token.
func (s *Server) chatsView() []settingsChat {
	if s.Cfg == nil {
		return nil
	}
	var out []settingsChat
	for _, c := range []struct {
		service string
		token   func(func(string) string) string
		saved   string
	}{
		{"telegram", s.Cfg.TelegramToken, s.Cfg.Telegram.Token},
		{"discord", s.Cfg.DiscordToken, s.Cfg.Discord.Token},
		{"slack", s.Cfg.SlackToken, s.Cfg.Slack.Token},
		{"whatsapp", s.Cfg.WhatsAppToken, s.Cfg.WhatsApp.Token},
		{"x", s.Cfg.XToken, s.Cfg.X.Token},
	} {
		sc := settingsChat{Service: c.service}
		if t := c.token(s.GetenvOrEmpty); t != "" {
			sc.Connected, sc.HasToken = true, true
		}
		switch {
		case strings.TrimSpace(c.saved) != "":
			sc.Source = "settings"
		case sc.Connected:
			sc.Source = "environment"
		}
		out = append(out, sc)
	}
	return out
}

func (s *Server) settingsGet(w http.ResponseWriter, r *http.Request) {
	if s.Cfg == nil {
		fail(w, http.StatusInternalServerError, "no configuration loaded")
		return
	}
	view := settingsView{
		DefaultProfile:      s.Cfg.DefaultProfile,
		SubagentMaxSteps:    s.Cfg.Subagents.MaxSteps,
		Permissions:         permissionsName(s.Cfg.Policy.Permissions),
		PermissionsRunning:  permissionsName(s.Permissions),
		RoutineProfile:      s.Cfg.RoutineProfile,
		RoutineUsing:        s.Cfg.RoutineProfileName(),
		PermissionsEnv:      s.Getenv != nil && s.Getenv("TALARIA_PERMISSIONS") != "",
		SubagentMaxParallel: s.Cfg.Subagents.MaxParallel,
		FilesRetentionHours: int(s.fileRetention() / time.Hour),
		FilesMaxTotalMB:     s.fileQuotaMB(),
		KeyEnvs:             config.DefaultKeyEnvs(),
		Presets:             config.Presets(),
		Strengths:           config.ProfileStrengths,
		Email:               s.emailView(),
		Calendars:           s.calendarsView(),
		Chats:               s.chatsView(),
	}
	view.Vault, view.VaultStatus = s.vaultView()
	view.VaultNone = view.VaultStatus == vaultNoneNote
	var backends *chat.Backends
	if s.Engine != nil {
		backends = s.Engine.Backends
	}
	if backends != nil {
		view.ActiveProfile = s.Engine.ActiveProfile(ChatID)
	}
	if defKeyEnv := os.Getenv("TALARIA_API_KEY"); defKeyEnv != "" {
		view.HasDefaultKey = true
		view.DefaultKeyEnv = "TALARIA_API_KEY"
		view.DefaultKeySet = true
	}
	view.FallbackOrder = s.Cfg.FallbackProfiles
	if f := strings.TrimSpace(s.Cfg.FallbackProfile); f != "" && !slices.Contains(view.FallbackOrder, f) {
		view.FallbackOrder = append([]string{f}, view.FallbackOrder...)
	}
	if view.FallbackOrder == nil {
		view.FallbackOrder = []string{}
	}
	for name, p := range s.Cfg.Profiles {
		sp := settingsProfile{Name: name, Type: p.Type, BaseURL: p.BaseURL, Region: p.Region, Project: p.Project, APIVersion: p.APIVersion, Model: p.Model, APIKeyEnv: p.APIKeyEnv, Best: p.BestFor, Notes: p.Notes, Fallbacks: p.Fallbacks}
		if st := s.Health.Get(name); !st.Working && time.Now().Before(st.Until) {
			sp.Failing, sp.FailingHard = st.Reason, st.Hard
		}
		if run, ok := s.Evals.Latest(name); ok && run.Counted > 0 {
			sp.Tested = run.Line()
		}
		if p.APIKey != "" {
			sp.HasKey = true
			sp.KeySource = "api_key in the config file"
		}
		if backends != nil {
			sp.Active = name == view.ActiveProfile
			sp.Default = name == backends.Default
			if be, err := backends.Open(name); err != nil {
				sp.Status = err.Error()
			} else {
				sp.Available = true
				sp.Status = be.Desc
				if be.Vision {
					sp.Traits = append(sp.Traits, "vision")
				}
				if be.Reasoning {
					sp.Traits = append(sp.Traits, "reasoning")
				}
			}
		}
		view.Profiles = append(view.Profiles, sp)
	}
	slices.SortFunc(view.Profiles, func(a, b settingsProfile) int { return cmp.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, view)
}

// settingsUpdateRequest is the payload for POST /api/settings.
type settingsUpdateRequest struct {
	Name                string                 `json:"name"`
	Type                string                 `json:"type,omitempty"`
	BaseURL             string                 `json:"base_url,omitempty"`
	Region              string                 `json:"region,omitempty"`      // Bedrock and Vertex
	Project             string                 `json:"project,omitempty"`     // Vertex
	APIVersion          string                 `json:"api_version,omitempty"` // Azure
	Model               string                 `json:"model,omitempty"`
	APIKey              string                 `json:"api_key,omitempty"`
	APIKeyEnv           string                 `json:"api_key_env,omitempty"`
	Delete              bool                   `json:"_delete,omitempty"`
	UseProfile          string                 `json:"use_profile,omitempty"`           // switch this chat to a profile, saving nothing
	TestProfile         string                 `json:"test_profile,omitempty"`          // send one tiny prompt through a profile, saving nothing
	ListModels          string                 `json:"list_models,omitempty"`           // ask a profile's provider which models its key can use, saving nothing
	BestFor             []string               `json:"best_for,omitempty"`              // what the profile is good at, for the router
	Notes               *string                `json:"notes,omitempty"`                 // what the owner says the profile is for
	Fallbacks           *[]string              `json:"fallbacks,omitempty"`             // this profile's own fallback list ([] returns it to the shared one)
	FallbackOrder       *[]string              `json:"fallback_order,omitempty"`        // the shared fallback list, in order
	Email               *emailUpdate           `json:"email,omitempty"`                 // replace the mailbox settings
	Calendar            *calendarUpdate        `json:"calendar,omitempty"`              // add, edit or delete a feed
	ChatToken           *chatTokenUpdate       `json:"chat_token,omitempty"`            // replace a bot token
	VaultCredential     *vaultCredentialUpdate `json:"vault_credential,omitempty"`      // add or delete a saved login
	TestEmail           bool                   `json:"test_email,omitempty"`            // list the mailbox's folders, saving nothing
	TestCalendar        string                 `json:"test_calendar,omitempty"`         // read one feed for a day, saving nothing
	TestX               bool                   `json:"test_x,omitempty"`                // check the X sign-in, saving nothing
	Permissions         string                 `json:"permissions,omitempty"`           // which calls ask first: deletes_and_posts or strict
	RoutineProfile      *string                `json:"routine_profile,omitempty"`       // the model routine jobs use: a profile, "default", or "" for automatic
	FilesRetentionHours *int                   `json:"files_retention_hours,omitempty"` // how long downloads live, 1 to 168 hours
	FilesMaxTotalMB     *int                   `json:"files_max_total_mb,omitempty"`    // cap on everything kept, 10 to 1024 MB
}

func (s *Server) settingsPost(w http.ResponseWriter, r *http.Request) {
	var in settingsUpdateRequest
	if !readJSON(w, r, &in) {
		return
	}
	if in.UseProfile != "" {
		if s.Engine == nil || s.Engine.Backends == nil {
			fail(w, http.StatusServiceUnavailable, "only one model is configured")
			return
		}
		if err := s.Engine.SetProfile(ChatID, strings.TrimSpace(in.UseProfile)); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if in.TestProfile != "" {
		if s.Engine == nil || s.Engine.Backends == nil {
			fail(w, http.StatusServiceUnavailable, "only one model is configured")
			return
		}
		name := strings.TrimSpace(in.TestProfile)
		open := s.Engine.Backends.Open
		if s.Engine.Backends.OpenRaw != nil {
			open = s.Engine.Backends.OpenRaw // the test is of this profile's own model: a fallback answering would hide that it is broken
		}
		be, err := open(name)
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		msg, err := be.Provider.Chat(ctx, provider.Request{Model: be.Model, Messages: []provider.Message{
			{Role: provider.RoleUser, Content: "Reply with exactly the word: ok"},
		}})
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "model": be.Model, "reply": firstLine(msg.Content)})
		return
	}
	if in.ListModels != "" {
		// The provider's own answer to "which models can this key use": what to look at when a model's name is refused.
		res, err := s.Cfg.Resolve(config.Overrides{Profile: strings.TrimSpace(in.ListModels)}, s.GetenvOrEmpty)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := res.CheckKey(); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		models, err := provider.ListModels(r.Context(), res.Spec())
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "models": models, "model": res.Model, "listed": slices.Contains(models, res.Model)})
		return
	}
	if in.TestEmail {
		if s.Mailbox == nil {
			fail(w, http.StatusBadRequest, "no mailbox is set up")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		folders, err := s.Mailbox.Folders(ctx)
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "folders": len(folders)})
		return
	}
	if in.TestCalendar != "" {
		if s.Calendars == nil {
			fail(w, http.StatusBadRequest, "no calendar is set up")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		now := time.Now().In(s.zone())
		from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		events, _, err := s.Calendars.Events(ctx, from, from.AddDate(0, 0, 1), strings.TrimSpace(in.TestCalendar), "")
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "events": len(events)})
		return
	}
	if in.TestX {
		if s.X == nil {
			fail(w, http.StatusBadRequest, "no X account is set up")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		account, err := s.X.Verify(ctx)
		if err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": account})
		return
	}
	if s.Cfg == nil || s.ConfigPath == "" {
		fail(w, http.StatusInternalServerError, "settings cannot be saved here")
		return
	}
	if in.Permissions != "" {
		s.savePermissions(w, in.Permissions)
		return
	}
	if in.RoutineProfile != nil {
		s.saveRoutineProfile(w, strings.TrimSpace(*in.RoutineProfile))
		return
	}
	if in.FallbackOrder != nil {
		s.saveFallbackOrder(w, *in.FallbackOrder)
		return
	}
	if in.FilesRetentionHours != nil {
		s.saveFilesRetention(w, *in.FilesRetentionHours)
		return
	}
	if in.FilesMaxTotalMB != nil {
		s.saveFilesQuota(w, *in.FilesMaxTotalMB)
		return
	}
	if in.Email != nil {
		s.saveEmail(w, in.Email)
		return
	}
	if in.Calendar != nil {
		s.saveCalendar(w, in.Calendar)
		return
	}
	if in.ChatToken != nil {
		s.saveChatToken(w, in.ChatToken)
		return
	}
	if in.VaultCredential != nil {
		s.saveVaultCredential(w, in.VaultCredential)
		return
	}
	if in.Name == "" {
		fail(w, http.StatusBadRequest, "give the profile a name")
		return
	}
	if !provider.Known(in.Type) {
		fail(w, http.StatusBadRequest, fmt.Sprintf("unknown profile type %q (use %s)", in.Type, provider.TypesText()))
		return
	}
	for _, b := range in.BestFor {
		if !slices.Contains(config.ProfileStrengths, b) {
			fail(w, http.StatusBadRequest, fmt.Sprintf("best_for must be any of: %s", strings.Join(config.ProfileStrengths, ", ")))
			return
		}
	}
	var fb []string
	if in.Fallbacks != nil {
		var err error
		if fb, err = s.checkProfileNames(*in.Fallbacks, in.Name); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	// Copy on write: the engine reads these profiles while chats run.
	profiles := make(map[string]config.Profile, len(s.Cfg.Profiles)+1)
	for k, v := range s.Cfg.Profiles {
		profiles[k] = v
	}
	if in.Delete {
		delete(profiles, in.Name)
	} else if p, ok := profiles[in.Name]; ok {
		// Edit existing profile
		if in.Type != "" {
			p.Type = in.Type
		}
		if in.BestFor != nil {
			p.BestFor = in.BestFor
		}
		if in.Notes != nil {
			p.Notes = tidyNotes(*in.Notes)
		}
		if in.Fallbacks != nil {
			p.Fallbacks = fb
		}
		if in.BaseURL != "" {
			p.BaseURL = in.BaseURL
		}
		if in.Region != "" {
			p.Region = in.Region
		}
		if in.Project != "" {
			p.Project = in.Project
		}
		if in.APIVersion != "" {
			p.APIVersion = in.APIVersion
		}
		if in.Model != "" {
			p.Model = in.Model
		}
		if in.APIKeyEnv != "" { // a named variable replaces a pasted key: keep secrets out of the file
			p.APIKeyEnv = in.APIKeyEnv
			p.APIKey = ""
		}
		if in.APIKey != "" {
			p.APIKey = in.APIKey
		}
		profiles[in.Name] = p
	} else {
		p := config.Profile{Type: in.Type, BaseURL: in.BaseURL, Model: in.Model, APIKeyEnv: in.APIKeyEnv, BestFor: in.BestFor, Fallbacks: fb,
			Region: in.Region, Project: in.Project, APIVersion: in.APIVersion}
		if in.Notes != nil {
			p.Notes = tidyNotes(*in.Notes)
		}
		if in.APIKey != "" {
			p.APIKey = in.APIKey
		}
		profiles[in.Name] = p
	}
	s.Cfg.SetProfiles(profiles)
	if err := config.Write(s.ConfigPath, s.Cfg); err != nil {
		s.logf("web: settings save: %v", err)
		fail(w, http.StatusInternalServerError, "could not save settings")
		return
	}
	s.Health.Forget(in.Name) // an edited profile (a new key, say) is tried afresh
	if s.Engine != nil && s.Engine.Backends != nil && s.Engine.Backends.Forget != nil {
		s.Engine.Backends.Forget() // added and changed profiles work at once, with no restart
	}
	out := map[string]any{"ok": true}
	if !in.Delete {
		// A profile saved with no key it can use is said so now, not when a message later falls back to another model.
		if r, err := s.Cfg.Resolve(config.Overrides{Profile: in.Name}, s.GetenvOrEmpty); err != nil {
			out["warning"] = err.Error()
		} else if err := r.CheckKey(); err != nil {
			out["warning"] = fmt.Sprintf("Saved, but it cannot be used yet: no key was pasted, and $%s is not set on the server. Paste the key in the API key field, or set that variable where Talaria runs and restart it.", r.KeyEnv)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// saveConfigQuiet saves the config file and returns the error, for a handler that answers in its own way.
func (s *Server) saveConfigQuiet() error {
	if err := config.Write(s.ConfigPath, s.Cfg); err != nil {
		s.logf("web: settings save: %v", err)
		return err
	}
	return nil
}

// writeConfig saves the config file, reporting failure.
func (s *Server) writeConfig(w http.ResponseWriter) bool {
	if err := config.Write(s.ConfigPath, s.Cfg); err != nil {
		s.logf("web: settings save: %v", err)
		fail(w, http.StatusInternalServerError, "could not save settings")
		return false
	}
	return true
}

// okRestart answers a save: a restart is needed when there is no live service
// to update, or the service only reads its settings when it starts.
func okRestart(w http.ResponseWriter, restart bool) {
	if restart {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restart_needed": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// saveFilesRetention sets how long downloads live on the server. The
// sweeper picks it up within the hour; nothing restarts.
func (s *Server) saveFilesRetention(w http.ResponseWriter, hours int) {
	if hours < files.MinRetentionHours || hours > files.MaxRetentionHours {
		fail(w, http.StatusBadRequest, fmt.Sprintf("files_retention_hours must be %d to %d", files.MinRetentionHours, files.MaxRetentionHours))
		return
	}
	s.Cfg.Files.RetentionHours = hours
	if !s.writeConfig(w) {
		return
	}
	okRestart(w, false)
}

// saveFilesQuota caps everything kept on the server, oldest evicted first.
// It applies to the next file saved; nothing restarts.
func (s *Server) saveFilesQuota(w http.ResponseWriter, mb int) {
	if mb < files.MinQuotaMB || mb > files.MaxQuotaMB {
		fail(w, http.StatusBadRequest, fmt.Sprintf("files_max_total_mb must be %d to %d", files.MinQuotaMB, files.MaxQuotaMB))
		return
	}
	s.Cfg.Files.MaxTotalMB = mb
	if !s.writeConfig(w) {
		return
	}
	okRestart(w, false)
}

// permissionsName is a permission mode as the page shows it: the empty one means the default.
func permissionsName(p string) string {
	if p == config.PermissionsStrict {
		return config.PermissionsStrict
	}
	return config.PermissionsDeletesAndPosts
}

// saveRoutineProfile chooses the model scheduled prompts (reminders, the morning brief, recipes) run on when they
// name none. It is read at each run, so it applies at once.
// tidyNotes keeps a profile's note to a short plain line.
func tidyNotes(n string) string {
	n = strings.Join(strings.Fields(n), " ")
	if r := []rune(n); len(r) > 200 {
		n = string(r[:200])
	}
	return n
}

// checkProfileNames makes sure a list of fallbacks names profiles that exist, none twice and not the profile itself.
func (s *Server) checkProfileNames(names []string, self string) ([]string, error) {
	out := []string{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || n == self || slices.Contains(out, n) {
			continue
		}
		if _, ok := s.Cfg.Profiles[n]; !ok {
			return nil, fmt.Errorf("%q is not one of your profiles", n)
		}
		out = append(out, n)
	}
	return out, nil
}

// saveFallbackOrder sets the shared list of models tried, in order, when one is not working. It takes effect at once.
func (s *Server) saveFallbackOrder(w http.ResponseWriter, names []string) {
	order, err := s.checkProfileNames(names, "")
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Cfg.FallbackProfile, s.Cfg.FallbackProfiles = "", order
	if !s.writeConfig(w) {
		return
	}
	if s.Engine != nil && s.Engine.Backends != nil && s.Engine.Backends.Forget != nil {
		s.Engine.Backends.Forget()
	}
	okRestart(w, false)
}

func (s *Server) saveRoutineProfile(w http.ResponseWriter, name string) {
	if _, known := s.Cfg.Profiles[name]; name != "" && name != "default" && !known {
		fail(w, http.StatusBadRequest, "that is not one of your profiles")
		return
	}
	s.Cfg.RoutineProfile = name
	if !s.writeConfig(w) {
		return
	}
	okRestart(w, false)
}

// savePermissions chooses which calls ask the user first. The agents read it when they are built, so it applies
// after a restart.
func (s *Server) savePermissions(w http.ResponseWriter, mode string) {
	if mode != config.PermissionsDeletesAndPosts && mode != config.PermissionsStrict {
		fail(w, http.StatusBadRequest, fmt.Sprintf("permissions must be %q or %q", config.PermissionsDeletesAndPosts, config.PermissionsStrict))
		return
	}
	s.Cfg.Policy.Permissions = mode
	if !s.writeConfig(w) {
		return
	}
	okRestart(w, permissionsName(s.Permissions) != mode || (s.Getenv != nil && s.Getenv("TALARIA_PERMISSIONS") != ""))
}

func (s *Server) saveEmail(w http.ResponseWriter, in *emailUpdate) {
	if a := strings.TrimSpace(in.Address); a != "" {
		if p, err := mail.ParseAddress(a); err != nil || p.Address != a {
			fail(w, http.StatusBadRequest, "the address is not an email address: write it as you@example.com")
			return
		}
	}
	e := s.Cfg.Email
	e.Address, e.User, e.Server = strings.TrimSpace(in.Address), strings.TrimSpace(in.User), strings.TrimSpace(in.Server)
	if in.Password != "" {
		e.Password = in.Password
	}
	if in.PasswordEnv != "" { // a named variable replaces a pasted password: keep secrets out of the file
		e.PasswordEnv, e.Password = strings.TrimSpace(in.PasswordEnv), ""
	}
	s.Cfg.Email = e
	if !s.writeConfig(w) {
		return
	}
	restart := false
	addr, user, pw, srv := mailbox.Merge(e.Address, e.User, e.Password, e.PasswordEnv, e.Server, s.Getenv)
	var problems []string
	var configured bool
	if key := s.Cfg.EmailAuth(s.getenv); key != "" { // OAuth: there is no password to ask for
		p, perr := mailbox.OAuthProviderFor(key, s.Cfg.EmailTenant(s.getenv))
		if perr != nil {
			problems, configured = []string{perr.Error()}, true
		} else {
			_, srv, problems, configured = mailbox.ResolveOAuth(addr, srv, p)
			pw = ""
		}
	} else {
		_, _, _, problems, configured = mailbox.Resolve(addr, pw, srv)
	}
	if s.Mailbox != nil {
		if configured && len(problems) == 0 {
			s.Mailbox.Set(addr, user, pw, srv)
		} else {
			restart = true // the live sign-in stays until a restart
		}
	} else if configured && len(problems) == 0 {
		restart = true // nothing live to update yet
	}
	okRestart(w, restart)
}

func (s *Server) saveCalendar(w http.ResponseWriter, in *calendarUpdate) {
	name := strings.TrimSpace(in.Name)
	if !config.ValidCalendarName(name) {
		fail(w, http.StatusBadRequest, "calendar names use lower-case letters, digits, - and _ (up to 32)")
		return
	}
	if in.Op != "add" && in.Op != "edit" && in.Op != "delete" {
		fail(w, http.StatusBadRequest, "op is add, edit or delete")
		return
	}
	if name == calendar.LocalCalendar {
		fail(w, http.StatusBadRequest, "Talaria's own calendar is always there")
		return
	}
	_, inCfg := s.Cfg.Calendars[name]
	inService := false
	if s.Calendars != nil {
		for _, n := range s.Calendars.Names() {
			if n == name && n != calendar.LocalCalendar && !inCfg {
				inService = true
			}
		}
	}
	switch in.Op {
	case "add":
		if inCfg || inService {
			fail(w, http.StatusBadRequest, "a calendar called "+name+" is already there")
			return
		}
	case "edit":
		if !inCfg {
			fail(w, http.StatusBadRequest, "it comes from the environment: change it where it is set")
			return
		}
	case "delete":
		if !inCfg {
			fail(w, http.StatusBadRequest, "it comes from the environment: remove it where it is set")
			return
		}
	}
	if in.Op == "delete" {
		calendars := make(map[string]config.Calendar, len(s.Cfg.Calendars))
		for k, v := range s.Cfg.Calendars {
			if k != name {
				calendars[k] = v
			}
		}
		s.Cfg.Calendars = calendars
		if !s.writeConfig(w) {
			return
		}
		if s.Calendars != nil {
			s.Calendars.Remove(name)
			okRestart(w, false)
			return
		}
		okRestart(w, true)
		return
	}
	url, err := calendar.NormalizeURL(in.URL)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	calendars := make(map[string]config.Calendar, len(s.Cfg.Calendars)+1)
	for k, v := range s.Cfg.Calendars {
		calendars[k] = v
	}
	calendars[name] = config.Calendar{URL: url, AllowPrivate: in.AllowPrivate}
	s.Cfg.Calendars = calendars
	if !s.writeConfig(w) {
		return
	}
	if s.Calendars != nil {
		s.Calendars.SetDirect(name, url, in.AllowPrivate)
		okRestart(w, false)
		return
	}
	okRestart(w, true)
}

func (s *Server) saveChatToken(w http.ResponseWriter, in *chatTokenUpdate) {
	if in.Service == "slack" || in.Service == "whatsapp" {
		fail(w, http.StatusBadRequest, in.Service+" needs more than one secret: set its variables where Talaria runs (see the README)")
		return
	}
	if in.Service != "telegram" && in.Service != "discord" && in.Service != "x" {
		fail(w, http.StatusBadRequest, "service is telegram, discord or x")
		return
	}
	if in.Token != "" && in.TokenEnv != "" {
		fail(w, http.StatusBadRequest, "set a token or a variable holding it, not both")
		return
	}
	gw := &s.Cfg.Telegram
	if in.Service == "discord" {
		gw = &s.Cfg.Discord
	}
	if in.Service == "x" {
		gw = &s.Cfg.X
	}
	if in.TokenEnv != "" {
		gw.TokenEnv, gw.Token = strings.TrimSpace(in.TokenEnv), ""
	} else {
		gw.Token, gw.TokenEnv = in.Token, ""
	}
	if !s.writeConfig(w) {
		return
	}
	okRestart(w, true) // the gateway signs in when it starts
}

// openVault unlocks the vault the browser fills saved logins from. The error
// says how to fix it: make a vault, or unlock it with its passphrase. The web
// password already gates this endpoint; the vault passphrase is still needed
// because it is what encrypts the file.
func (s *Server) openVault() (*vault.Vault, error) {
	if s.Cfg == nil || s.ConfigPath == "" {
		return nil, errors.New("settings cannot be saved here")
	}
	pw, err := vault.Passphrase(s.Getenv, s.Cfg.Vault.KeyFile)
	if err != nil {
		return nil, err
	}
	return vault.Open(filepath.Join(filepath.Dir(s.ConfigPath), "vault.enc"), pw, nil)
}

const vaultNoneNote = "There is no vault yet. Make one here, then add logins to it."

// vaultView lists the saved logins for Settings: names, kinds, sites and
// usernames, never secrets. The status says why there is nothing to show.
func (s *Server) vaultView() ([]settingsVault, string) {
	if s.ConfigPath != "" { // no vault file is no vault, whether or not a passphrase has been given for one
		if _, err := os.Stat(filepath.Join(filepath.Dir(s.ConfigPath), "vault.enc")); errors.Is(err, os.ErrNotExist) {
			return nil, vaultNoneNote
		}
	}
	v, err := s.openVault()
	if err != nil {
		if errors.Is(err, vault.ErrNoVault) {
			return nil, vaultNoneNote
		}
		return nil, err.Error()
	}
	names := v.Usernames()
	var out []settingsVault
	for _, info := range v.List() {
		if info.Kind == vault.KindOAuth {
			continue // a sign-in to a connected service, not something to type into a page
		}
		out = append(out, settingsVault{Name: info.Name, Kind: info.Kind, Username: names[info.Name], Sites: info.Sites})
	}
	return out, ""
}

// saveVaultCredential adds or deletes one saved login. It takes effect at
// once: the vault file is reread whenever it changes, with no restart. What is
// added is validated like at the command line: a name, a password or value,
// and the sites it may be used on, so a saved credential can never work
// anywhere, including on a page made to steal it.
func (s *Server) saveVaultCredential(w http.ResponseWriter, in *vaultCredentialUpdate) {
	if in.Op == "init" {
		s.initVault(w)
		return
	}
	v, err := s.openVault()
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	sites := splitSites(in.Sites)
	name := strings.TrimSpace(in.Name)
	switch in.Op {
	case "delete":
		if name == "" {
			fail(w, http.StatusBadRequest, "name the login to delete")
			return
		}
		if err := v.Remove(name); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "add":
		// A new login never replaces another: two logins on one site (a personal and a work account) each keep
		// their own label, and a label already in use is refused with what to do instead.
		if name == "" {
			name = vaultLabel(v, sites, in.Username)
		} else {
			name = vaultSlug(name)
			if _, taken := v.Get(name); taken {
				fail(w, http.StatusConflict, "a login called "+name+" is already saved: give this one another label, or edit that one")
				return
			}
		}
		cred := vault.Credential{Name: name, Secret: in.Password, Sites: sites}
		if strings.TrimSpace(in.Username) != "" {
			cred.Kind, cred.Username = vault.KindLogin, strings.TrimSpace(in.Username)
		} else {
			cred.Kind = vault.KindSecret
		}
		if err := v.Add(cred); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	case "edit":
		// Its username and sites change as given; its password only when a new one is typed, since the old one is
		// never shown to be typed again.
		_, err := v.Update(name, func(c *vault.Credential) error {
			if c.Kind == vault.KindOAuth {
				return errors.New("that is a connected service's sign-in, which is changed by signing in again")
			}
			if u := strings.TrimSpace(in.Username); c.Kind == vault.KindLogin && u != "" {
				c.Username = u
			}
			if in.Password != "" {
				c.Secret = in.Password
			}
			c.Sites = sites
			return c.Validate()
		})
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	default:
		fail(w, http.StatusBadRequest, "op is add, edit, delete or init")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name})
}

// initVault makes the vault from Settings when there is none. With a passphrase already given to Talaria
// ($TALARIA_VAULT_PASSPHRASE, or a key file) that is used; otherwise a random key is written to vault.key beside
// the config file, readable only by Talaria's user, and the config is pointed at it. That key is what opens the
// vault: a backup leaves it out, so it must be kept apart.
func (s *Server) initVault(w http.ResponseWriter) {
	if s.Cfg == nil || s.ConfigPath == "" {
		fail(w, http.StatusBadRequest, "settings cannot be saved here")
		return
	}
	path := filepath.Join(filepath.Dir(s.ConfigPath), "vault.enc")
	if _, err := os.Stat(path); err == nil {
		fail(w, http.StatusConflict, "there is a vault already")
		return
	}
	pw, err := vault.Passphrase(s.Getenv, s.Cfg.Vault.KeyFile)
	newKey := ""
	if err != nil {
		if s.Cfg.Vault.KeyFile != "" || (s.Getenv != nil && s.Getenv("TALARIA_VAULT_PASSPHRASE") != "") {
			fail(w, http.StatusBadRequest, err.Error()) // a key is set but cannot be read: that is to be fixed, not replaced
			return
		}
		newKey = filepath.Join(filepath.Dir(s.ConfigPath), "vault.key")
		if _, err := os.Stat(newKey); err == nil {
			fail(w, http.StatusConflict, newKey+" exists but the config does not name it: set vault.key_file to it, or move it away")
			return
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			fail(w, http.StatusInternalServerError, "could not make a key")
			return
		}
		pw = hex.EncodeToString(raw)
		if err := os.WriteFile(newKey, []byte(pw+"\n"), 0o600); err != nil {
			fail(w, http.StatusInternalServerError, "could not write the vault key: "+err.Error())
			return
		}
	}
	if _, err := vault.Create(path, pw); err != nil {
		if newKey != "" {
			os.Remove(newKey) // no key is left for a vault that was not made
		}
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if newKey != "" {
		s.Cfg.Vault.KeyFile = newKey
		if !s.writeConfig(w) {
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key_file": newKey})
}

// splitSites reads the comma- or space-separated sites a login may be used on.
func splitSites(in string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(in, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// vaultSlug makes a label the vault accepts from what was typed: "Work X" becomes "work-x".
func vaultSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-._")
	if len(out) > 32 {
		out = strings.Trim(out[:32], "-._")
	}
	if out == "" {
		out = "login"
	}
	return out
}

// vaultLabel makes a label no other login has, from its first site and the username: x.com and "ayo" make
// "x-ayo", and a second one "x-ayo-2".
func vaultLabel(v *vault.Vault, sites []string, username string) string {
	base := "login"
	if len(sites) > 0 {
		host := strings.ToLower(sites[0])
		if i := strings.Index(host, "://"); i >= 0 {
			host = host[i+3:]
		}
		host = strings.TrimPrefix(strings.SplitN(host, ":", 2)[0], "www.")
		if i := strings.LastIndex(host, "."); i > 0 {
			host = host[:i] // x.com is x; mail.google.com is mail.google
		}
		base = host
	}
	if u := strings.TrimSpace(username); u != "" {
		base += "-" + strings.SplitN(u, "@", 2)[0]
	}
	base = vaultSlug(base)
	name := base
	for i := 2; ; i++ {
		if _, taken := v.Get(name); !taken {
			return name
		}
		name = base + "-" + strconv.Itoa(i)
	}
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	epoch, _ := strconv.ParseInt(r.URL.Query().Get("epoch"), 10, 64)
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	ch, cancel := s.Hub.Subscribe(epoch, after)
	defer cancel()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\n\n")
	rc.Flush()
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			rc.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			raw, _ := json.Marshal(ev)
			if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
				return
			}
			rc.Flush()
		}
	}
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text     string
		Telegram bool
		// Cid is an id the phone makes for each message it sends, so one that is sent again after the connection dropped
		// is taken once: the answer may have been lost on the way back, not the message.
		Cid string
	}
	if !readJSON(w, r, &in) {
		return
	}
	text := strings.TrimSpace(in.Text)
	switch {
	case text == "":
		fail(w, http.StatusBadRequest, "there is nothing to send")
		return
	case len([]rune(text)) > maxMessage:
		fail(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("that is longer than %d characters", maxMessage))
		return
	}
	s.Hub.Seen()
	if in.Cid != "" && s.sentBefore(in.Cid) {
		w.WriteHeader(http.StatusNoContent) // already taken: say so, as if it had just been
		return
	}
	s.accept(text, in.Telegram)
	w.WriteHeader(http.StatusNoContent)
}

// sentBefore remembers the ids of the last messages taken, and says whether this one is among them.
func (s *Server) sentBefore(cid string) bool {
	if len(cid) > 64 {
		cid = cid[:64]
	}
	s.cidMu.Lock()
	defer s.cidMu.Unlock()
	if slices.Contains(s.cids, cid) {
		return true
	}
	s.cids = append(s.cids, cid)
	if len(s.cids) > 200 {
		s.cids = s.cids[len(s.cids)-200:]
	}
	return false
}

// telegramAsk is added, out of sight, to a message sent with "also send to Telegram" on.
const telegramAsk = "\n\n(When you have finished, also send me the result on Telegram with telegram_notify, written so it reads on its own.)"

func (s *Server) approve(w http.ResponseWriter, r *http.Request) { s.decide(w, r) }

func (s *Server) presence(w http.ResponseWriter, r *http.Request) {
	var in struct{ Visible bool }
	if !readJSON(w, r, &in) {
		return
	}
	if in.Visible {
		s.Hub.Seen()
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- files ----

// fileStore is where uploads and generated PDFs live. An explicit store wins
// (tests set one); otherwise it is a files directory next to the config file,
// shared with the agent's file tools.
func (s *Server) fileStore() *files.Store {
	if s.Files != nil {
		return s.Files
	}
	if s.ConfigPath == "" {
		return nil
	}
	mb := 0
	if s.Cfg != nil {
		mb = s.Cfg.Files.MaxTotalMB
	}
	return &files.Store{Dir: filepath.Join(filepath.Dir(s.ConfigPath), "files"), MaxTotalBytes: files.QuotaBytes(mb),
		Retention: s.fileRetention()}
}

// fileQuotaMB is the cap on everything kept, in megabytes.
func (s *Server) fileQuotaMB() int {
	if s.Cfg != nil && s.Cfg.Files.MaxTotalMB > 0 {
		return s.Cfg.Files.MaxTotalMB
	}
	return int(files.DefaultMaxTotalBytes >> 20)
}

// fileRetention is the download lifetime the admin sets, 12 hours by default.
func (s *Server) fileRetention() time.Duration {
	hours := files.DefaultRetentionHours
	if s.Cfg != nil {
		hours = files.ClampRetention(s.Cfg.Files.RetentionHours)
	}
	return time.Duration(hours) * time.Hour
}

func (s *Server) purgeFiles() {
	st := s.fileStore()
	if st == nil {
		return
	}
	if n, err := st.Purge(s.fileRetention()); err != nil {
		s.logf("web: files purge: %v", err)
	} else if n > 0 {
		s.logf("web: files purge: deleted %d expired", n)
	}
}

// sweepFiles deletes expired downloads every hour until the server stops.
func (s *Server) sweepFiles(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.purgeFiles()
		}
	}
}

// upload keeps one PDF or image from the page and tells the conversation, so
// the agent sees it the same way it sees anything the user sends.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	st := s.fileStore()
	if st == nil {
		fail(w, http.StatusInternalServerError, "files are not set up here")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxBytes+1<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(w, http.StatusBadRequest, "that upload did not arrive whole; try a smaller file")
		return
	}
	fh, hdr, err := r.FormFile("file")
	if err != nil {
		fail(w, http.StatusBadRequest, "attach a PDF or an image")
		return
	}
	defer fh.Close()
	raw, err := io.ReadAll(io.LimitReader(fh, files.MaxBytes+1))
	if err != nil {
		fail(w, http.StatusBadRequest, "that upload could not be read")
		return
	}
	f, err := st.Save(hdr.Filename, raw, files.OriginUpload)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.purgeFiles()
	s.Hub.AddUser("Uploaded " + f.Name + " — /api/files/" + f.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": f.ID, "name": f.Name, "mime": f.MIME, "size": f.Size,
	})
}

// filesList names every kept file, newest first.
func (s *Server) filesList(w http.ResponseWriter, r *http.Request) {
	st := s.fileStore()
	if st == nil {
		fail(w, http.StatusInternalServerError, "files are not set up here")
		return
	}
	s.purgeFiles()
	list, err := st.List()
	if err != nil {
		fail(w, http.StatusInternalServerError, "could not list files")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": list, "retention_hours": int(s.fileRetention() / time.Hour)})
}

// download serves one kept file. Expired files are already gone: purging on
// every download means a stale link stops working within the hour.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	st := s.fileStore()
	if st == nil {
		fail(w, http.StatusInternalServerError, "files are not set up here")
		return
	}
	s.purgeFiles()
	f, raw, err := st.Open(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such file: it may have expired")
		return
	}
	w.Header().Set("Content-Type", f.MIME)
	disposition := "attachment"
	if r.URL.Query().Get("inline") == "1" {
		// The viewer shows a kept PDF or image inside the app, in a frame of
		// its own page and nowhere else. The store keeps only PDFs and images
		// (it checks the bytes, and nosniff holds the browser to the type), so
		// nothing served this way can run as a page.
		disposition = "inline"
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; object-src 'self'; frame-ancestors 'self'")
		if f.MIME == files.MIMEMade {
			// A page the agent made: it runs as an origin of its own with no script, no network, no forms and no
			// way to read this app, whatever its markup says.
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'")
		}
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	}
	w.Header().Set("Content-Disposition", disposition+"; filename="+strconv.Quote(f.Name))
	http.ServeContent(w, r, f.Name, f.Created, bytes.NewReader(raw))
}

// ---- today ----

func (s *Server) zone() *time.Location {
	if s.Sources.Zone != nil {
		return s.Sources.Zone
	}
	return time.UTC
}

func (s *Server) today(w http.ResponseWriter, r *http.Request) {
	s.cacheMu.Lock()
	if r.URL.Query().Get("fresh") == "" && time.Since(s.todayAt) < 45*time.Second && s.todayJSON != nil {
		raw := s.todayJSON
		s.cacheMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw)
		return
	}
	s.cacheMu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	out := map[string]any{"now": time.Now().In(s.zone()), "zone": s.zone().String(), "agenda": []AgendaItem{}, "mail": map[string]any{"unread": 0, "items": []MailItem{}}}
	var wg sync.WaitGroup
	if s.Sources.Agenda != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, note, err := s.Sources.Agenda(ctx)
			s.cacheMu.Lock()
			defer s.cacheMu.Unlock()
			out["agendaOn"] = true
			if err != nil {
				out["agendaError"] = err.Error()
				return
			}
			if items != nil {
				out["agenda"] = items
			}
			if note != "" {
				out["agendaNote"] = note
			}
		}()
	}
	if s.Sources.Mail != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unread, items, err := s.Sources.Mail(ctx)
			s.cacheMu.Lock()
			defer s.cacheMu.Unlock()
			out["mailOn"] = true
			if err != nil {
				out["mailError"] = err.Error()
				return
			}
			if items == nil {
				items = []MailItem{}
			}
			out["mail"] = map[string]any{"unread": unread, "items": items}
		}()
	}
	wg.Wait()
	s.cacheMu.Lock()
	out["jobs"] = []JobInfo{}
	s.cacheMu.Unlock()
	if s.Sources.Jobs != nil {
		out["jobs"] = s.Sources.Jobs()
	}
	s.purgeFiles()
	out["files"] = []files.File{}
	out["files_retention_hours"] = int(s.fileRetention() / time.Hour)
	out["files_quota_mb"] = s.fileQuotaMB()
	if st := s.fileStore(); st != nil {
		if list, err := st.List(); err == nil {
			out["files"] = list
		}
	}
	out["pending"] = len(s.Hub.Pending())
	raw, _ := json.Marshal(out)
	s.cacheMu.Lock()
	// Only a complete answer is kept: one with a section that failed is tried again next time.
	if out["agendaError"] == nil && out["mailError"] == nil {
		s.todayAt, s.todayJSON = time.Now(), raw
	}
	s.cacheMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(raw)
}

// ---- agents ----

// agents is what the Agents screen shows besides the live list, which arrives over the event stream: what is set up
// to run on its own, and what has finished lately.
func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"agents": s.Hub.Workers(), "recent": s.Hub.Recent(), "jobs": []JobInfo{}}
	if s.Sources.Jobs != nil {
		out["jobs"] = s.Sources.Jobs()
	}
	out["tasks"] = []TaskInfo{}
	if s.Sources.Tasks != nil {
		if t := s.Sources.Tasks(); t != nil {
			out["tasks"] = t
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- control ----

func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"version": s.Version, "model": s.Model, "uptimeSec": int64(time.Since(s.Started).Seconds()),
		"paused": s.Pause != nil && s.Pause.Paused(), "activity": s.Hub.Activity(24),
		"jobs": []JobInfo{}, "links": []LinkInfo{}, "pending": len(s.Hub.Pending()), "permissions": permissionsName(s.Permissions),
	}
	if s.Sources.Jobs != nil {
		out["jobs"] = s.Sources.Jobs()
	}
	if s.Sources.Links != nil {
		out["links"] = s.Sources.Links()
	}
	if s.Push != nil {
		out["push"] = map[string]any{"available": true, "devices": s.Push.Count()}
	} else {
		out["push"] = map[string]any{"available": false, "devices": 0}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	var in struct{ Paused bool }
	if !readJSON(w, r, &in) {
		return
	}
	if s.Pause == nil {
		fail(w, http.StatusNotImplemented, "pausing is not set up")
		return
	}
	if err := s.Pause.SetPaused(in.Paused); err != nil {
		fail(w, http.StatusInternalServerError, "could not change that: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"paused": s.Pause.Paused()})
}

// jobAction pauses, resumes or removes one standing job from the Agents or Today screen. The page sends
// only a kind, an id and an action; what those mean for each store stays with the wiring that built Sources.
func (s *Server) jobAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind   string `json:"kind"`
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	switch in.Kind {
	case "GOAL", "WATCH", "TIME":
	default:
		fail(w, http.StatusBadRequest, "unknown kind of job")
		return
	}
	switch in.Action {
	case "pause", "resume", "delete":
	default:
		fail(w, http.StatusBadRequest, "unknown action")
		return
	}
	if strings.TrimSpace(in.ID) == "" {
		fail(w, http.StatusBadRequest, "no job was named")
		return
	}
	if s.Sources.JobAction == nil {
		fail(w, http.StatusNotImplemented, "acting on jobs is not set up")
		return
	}
	if err := s.Sources.JobAction(in.Kind, in.ID, in.Action); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	out := map[string]any{"ok": true, "jobs": []JobInfo{}}
	if s.Sources.Jobs != nil {
		out["jobs"] = s.Sources.Jobs()
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- push ----

func (s *Server) pushKey(w http.ResponseWriter, r *http.Request) {
	if s.Push == nil {
		fail(w, http.StatusNotImplemented, "notifications are not set up")
		return
	}
	key, err := s.Push.PublicKey()
	if err != nil {
		fail(w, http.StatusInternalServerError, "could not make the notification key")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": key})
}

func (s *Server) pushSubscribe(w http.ResponseWriter, r *http.Request) {
	if s.Push == nil {
		fail(w, http.StatusNotImplemented, "notifications are not set up")
		return
	}
	var sub Subscription
	if !readJSON(w, r, &sub) {
		return
	}
	if err := s.Push.Subscribe(sub); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if s.Push == nil {
		fail(w, http.StatusNotImplemented, "notifications are not set up")
		return
	}
	var in struct{ Endpoint string }
	if !readJSON(w, r, &in) {
		return
	}
	s.Push.Unsubscribe(in.Endpoint)
	w.WriteHeader(http.StatusNoContent)
}
