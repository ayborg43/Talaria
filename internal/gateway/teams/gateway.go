package teams

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"talaria/internal/agent"
	"talaria/internal/gateway/chat"
)

const (
	messageLimit = 3500 // Teams takes far longer messages; a reply this long is easier read in parts
	editInterval = 1500 * time.Millisecond
	maxBody      = 1 << 20 // an activity is small, and the address is on the internet
	maxSeen      = 1000
	maxSent      = 2000 // the messages whose Teams ids are kept, so they can be edited
)

// unsupported is what a person is told when they send something that is not words.
const unsupported = "I can only read text messages here for now."

// Gateway connects Teams to agents. Microsoft calls Handler with each activity, and a chat.Engine does the rest.
//
// Only people on the allowlist are served. With an empty allowlist it runs in setup mode: it never starts an agent and
// only tells people their object ID, so it can be added.
type Gateway struct {
	API      *API
	Verifier *Verifier
	Allowed  map[int64]bool
	// RefsPath is where the chats of allowed people are kept, so scheduled messages reach them after a restart.
	RefsPath string
	NewAgent func(chatID int64, approve func(name, args string) bool) *agent.Agent
	Logf     func(format string, args ...any)
	Stream   bool

	ApprovalTimeout time.Duration

	Environment       string
	Environments      *chat.Environments
	Permissions       chat.Permissions
	MessagesPerMinute int

	Commands      map[string]chat.Command
	OnUserMessage func(chatID int64)
	// Mention passes "@name …" to a project's staff member (see chat.Engine.Mention).
	Mention        func(chatID int64, text string) (string, bool)
	StopBackground func(chatID int64) int

	Backends    *chat.Backends
	Prefs       chat.ChatPrefs
	OutboxPath  string
	HeldPath    string
	Agents      func() []chat.Persona
	Destructive bool

	once      sync.Once
	eng       *chat.Engine
	tr        *transport
	ready     chan struct{}
	readyOnce sync.Once

	seenMu sync.Mutex
	seen   map[string]bool
	order  []string
}

func (g *Gateway) setup() {
	g.once.Do(func() {
		g.tr = &transport{api: g.API, refs: openRefs(g.RefsPath, g.Allowed), sent: map[int64]string{}}
		g.eng = &chat.Engine{
			T: g.tr, Allowed: g.Allowed, NewAgent: g.NewAgent, Logf: g.Logf, Stream: g.Stream,
			ApprovalTimeout: g.ApprovalTimeout,
			Environment:     g.Environment, Environments: g.Environments,
			Backends: g.Backends, Prefs: g.Prefs, Permissions: g.Permissions,
			Commands: g.Commands, OnUserMessage: g.OnUserMessage, Mention: g.Mention, StopBackground: g.StopBackground,
			MessagesPerMinute: g.MessagesPerMinute,
			HeldPath:          g.HeldPath, Destructive: g.Destructive, Agents: g.Agents,
		}
		if g.OutboxPath != "" {
			g.eng.Outbox = &chat.Outbox{Path: g.OutboxPath}
		}
		g.seen = map[string]bool{}
		g.ready = make(chan struct{})
	})
}

func (g *Gateway) logf(format string, args ...any) {
	if g.Logf != nil {
		g.Logf(format, args...)
	}
}

// Run serves until ctx ends. There is no connection to keep: Microsoft calls Handler.
func (g *Gateway) Run(ctx context.Context) error {
	g.setup()
	g.eng.Start(ctx)
	g.readyOnce.Do(func() { close(g.ready) })
	<-ctx.Done()
	g.eng.Wait(5 * time.Second)
	return ctx.Err()
}

// Send delivers text to a person, if they have written to the bot before (Teams lets a bot write only into a chat
// that exists). It is safe to call from other goroutines (the scheduler).
func (g *Gateway) Send(ctx context.Context, user int64, text string) {
	g.setup()
	g.eng.Send(ctx, user, text)
}

// Selection reports the model profile and environment a chat has chosen, as names; "" means the default.
func (g *Gateway) Selection(user int64) (profile, environment string) {
	g.setup()
	return g.eng.Selection(user)
}

// Activity is what Microsoft sends, reduced to what the gateway reads.
type Activity struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	ServiceURL string `json:"serviceUrl"`
	ChannelID  string `json:"channelId"`
	From       struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		AAD  string `json:"aadObjectId"`
	} `json:"from"`
	Conversation struct {
		ID   string `json:"id"`
		Type string `json:"conversationType"`
	} `json:"conversation"`
	Text  string          `json:"text"`
	Value json.RawMessage `json:"value"`
}

// Handler is the address Microsoft calls (the bot's messaging endpoint): mount it on the public https address.
func (g *Gateway) Handler() http.Handler {
	g.setup()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		var a Activity
		if json.Unmarshal(body, &a) != nil {
			http.Error(w, "not an activity", http.StatusBadRequest)
			return
		}
		// Nothing in the call is believed until Microsoft's token for it is: who sent it, and where to answer.
		if err := g.Verifier.Verify(r.Context(), r.Header.Get("Authorization"), a.ServiceURL); err != nil {
			g.logf("teams: refused a call: %v", err)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		go g.onActivity(a)
	})
}

// remember says whether an activity is new: Microsoft sends one again when it was slow to be taken.
func (g *Gateway) remember(id string) bool {
	if id == "" {
		return true
	}
	g.seenMu.Lock()
	defer g.seenMu.Unlock()
	if g.seen[id] {
		return false
	}
	g.seen[id] = true
	g.order = append(g.order, id)
	if len(g.order) > maxSeen {
		delete(g.seen, g.order[0])
		g.order = g.order[1:]
	}
	return true
}

var (
	mentionRe = regexp.MustCompile(`(?s)<at>.*?</at>`)
	tagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
)

// words is the text of a message as typed: Teams may send it as HTML.
func words(text string) string {
	text = mentionRe.ReplaceAllString(text, "")
	if strings.Contains(text, "<") && strings.Contains(text, ">") {
		text = strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "</p>", "\n").Replace(text)
		text = html.UnescapeString(tagRe.ReplaceAllString(text, ""))
	}
	return strings.TrimSpace(text)
}

func (g *Gateway) onActivity(a Activity) {
	select {
	case <-g.ready:
	case <-time.After(10 * time.Second):
		return
	}
	if a.Type != "message" || !strings.EqualFold(a.Conversation.Type, "personal") || a.Conversation.ID == "" || !g.remember(a.ID) {
		return // one-to-one chats only: in a channel or group, others would read what the agent says
	}
	uid, ok := UserNumber(a.From.AAD)
	if !ok {
		return
	}
	if !g.tr.api.trusted(a.ServiceURL) {
		g.logf("teams: a message named a service address that is not Microsoft's; ignored")
		return
	}
	g.tr.refs.put(uid, Ref{AAD: strings.ToLower(a.From.AAD), Name: a.From.Name, Conv: a.Conversation.ID, Service: a.ServiceURL})
	ctx := context.Background()
	if len(a.Value) > 0 && string(a.Value) != "null" {
		var v struct {
			Talaria string `json:"talaria"`
		}
		json.Unmarshal(a.Value, &v)
		g.onButton(ctx, uid, v.Talaria)
		return
	}
	if t := words(a.Text); t != "" {
		g.eng.Incoming(uid, uid, t)
	} else if g.Allowed[uid] {
		g.eng.Send(ctx, uid, unsupported)
	}
}

// onButton handles a press on a card's button. The outcome is a message of its own.
func (g *Gateway) onButton(ctx context.Context, uid int64, data string) {
	if token, choice, ok := chat.ParseApproval(data); ok {
		decision, choice := g.eng.Decide(token, uid, uid, choice)
		switch decision {
		case chat.DecisionExpired:
			g.eng.Send(ctx, uid, chat.MsgExpired)
		case chat.DecisionForbidden:
		case chat.DecisionAnswered:
			g.eng.Send(ctx, uid, chat.MsgAnswered)
		default:
			g.eng.Send(ctx, uid, chat.Verdict(choice))
		}
		return
	}
	if panelID, idx, ok := chat.ParseChoice(data); ok {
		g.eng.Incoming(uid, uid, chat.PickText(panelID, idx))
	}
}

// transport is Teams as the chat engine sees it. A chat is a person, and its messages go to their chat with the bot.
type transport struct {
	api  *API
	refs *refs

	mu    sync.Mutex
	next  int64
	sent  map[int64]string // the engine's number for a message → its Teams id
	order []int64
	typed atomic.Int64
}

func (*transport) Service() string             { return "Teams" }
func (*transport) MaxMessage() int             { return messageLimit }
func (*transport) EditInterval() time.Duration { return editInterval }
func (*transport) Markdown() bool              { return true }
func (*transport) CommandPrefix() string       { return "/" }

// FormatID shows a person's object ID, which is what the allowlist takes.
func (t *transport) FormatID(id int64) string {
	if ref, ok := t.refs.get(id); ok {
		return ref.AAD
	}
	return "(unknown: write to the bot first)"
}

var errNoChat = errors.New("this person has not written to the bot in Teams yet, so there is no chat to send to")

func (t *transport) keep(id string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.next++
	n := t.next
	t.sent[n] = id
	t.order = append(t.order, n)
	if len(t.order) > maxSent {
		delete(t.sent, t.order[0])
		t.order = t.order[1:]
	}
	return n
}

func (t *transport) send(ctx context.Context, chatID int64, text string, card *Card) (int64, error) {
	ref, ok := t.refs.get(chatID)
	if !ok {
		return 0, errNoChat
	}
	id, err := t.api.Send(ctx, ref.Service, ref.Conv, text, card)
	if err != nil {
		return 0, err
	}
	return t.keep(id), nil
}

func (t *transport) Send(ctx context.Context, chatID int64, text string) (int64, error) {
	if id, labels, ok := chat.ParseChoicePanel(text); ok && len(labels) <= 10 {
		card := &Card{Text: text}
		for i, l := range labels {
			card.Buttons = append(card.Buttons, Button{Title: l, Data: chat.ChoiceData(id, i)})
		}
		return t.send(ctx, chatID, "", card)
	}
	return t.send(ctx, chatID, text, nil)
}

func (t *transport) Edit(ctx context.Context, chatID, msg int64, text string) error {
	ref, ok := t.refs.get(chatID)
	if !ok {
		return errNoChat
	}
	t.mu.Lock()
	id, ok := t.sent[msg]
	t.mu.Unlock()
	if !ok {
		return errGone
	}
	return t.api.Update(ctx, ref.Service, ref.Conv, id, text)
}

func (*transport) Classify(err error) chat.EditOutcome {
	if errors.Is(err, errGone) {
		return chat.EditGone
	}
	return chat.EditFailed
}

// Typing shows the bot is working, at most every few seconds.
func (t *transport) Typing(ctx context.Context, chatID int64) error {
	now := time.Now().UnixNano()
	if last := t.typed.Load(); now-last < int64(3*time.Second) {
		return nil
	}
	t.typed.Store(now)
	ref, ok := t.refs.get(chatID)
	if !ok {
		return nil
	}
	return t.api.Typing(ctx, ref.Service, ref.Conv)
}

func (t *transport) SendApproval(ctx context.Context, chatID int64, text, token string, always bool) (int64, error) {
	card := &Card{Text: text, Buttons: []Button{{Title: "Allow", Data: chat.ApprovalData(token, chat.ChoiceAllow)}}}
	if always {
		card.Buttons = append(card.Buttons, Button{Title: "Always", Data: chat.ApprovalData(token, chat.ChoiceAlways)})
	}
	card.Buttons = append(card.Buttons, Button{Title: "Deny", Data: chat.ApprovalData(token, chat.ChoiceDeny)})
	return t.send(ctx, chatID, "", card)
}
