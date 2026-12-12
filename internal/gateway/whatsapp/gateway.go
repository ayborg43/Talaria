package whatsapp

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"talaria/internal/agent"
	"talaria/internal/gateway/chat"
)

const messageLimit = 3500 // WhatsApp allows 4096 characters in a message; leave headroom

// maxSeen bounds the message IDs remembered to spot one Meta delivers twice.
const maxSeen = 1000

// unsupported is what a person is told when they send something that is not words.
const unsupported = "I can only read text messages here for now."

// Gateway connects WhatsApp messages to agents. Meta calls Handler with each one, and a chat.Engine does the rest.
//
// Only messages from allowlisted numbers are served. With an empty allowlist it runs in setup mode: it never starts an
// agent and only tells people their number so it can be added.
type Gateway struct {
	API     *API
	Allowed map[int64]bool
	// VerifyToken is chosen by the owner and entered in Meta's webhook setup; AppSecret signs what Meta sends.
	VerifyToken string
	AppSecret   string
	// NewAgent builds a fresh conversation for a chat. approve must be installed as the agent's Approve func.
	NewAgent func(chatID int64, approve func(name, args string) bool) *agent.Agent
	Logf     func(format string, args ...any)

	ApprovalTimeout time.Duration // default 5m

	Environment       string
	Environments      *chat.Environments
	Permissions       chat.Permissions
	MessagesPerMinute int

	Commands      map[string]chat.Command
	OnUserMessage func(chatID int64)
	// Mention passes "@name …" to a project's staff member (see chat.Engine.Mention).
	Mention        func(chatID int64, text string) (string, bool)
	StopBackground func(chatID int64) int

	Backends   *chat.Backends
	Prefs      chat.ChatPrefs
	OutboxPath string
	HeldPath   string
	Agents     func() []chat.Persona
	// Destructive says only deleting and posting ask; see chat.Engine.
	Destructive bool

	once sync.Once
	eng  *chat.Engine
	// ready closes once Run has started the engine: a call from Meta that arrives before then waits for it.
	ready     chan struct{}
	readyOnce sync.Once
	tr        *transport

	seenMu sync.Mutex
	seen   map[string]bool
	order  []string
}

func (g *Gateway) setup() {
	g.once.Do(func() {
		g.tr = &transport{api: g.API}
		// Stream is off: a WhatsApp message cannot be edited, so a reply is sent once, finished.
		g.eng = &chat.Engine{
			T: g.tr, Allowed: g.Allowed, NewAgent: g.NewAgent, Logf: g.Logf, Stream: false,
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

// Handler is the address Meta calls: mount it where the webhook was told to point.
func (g *Gateway) Handler() http.Handler {
	g.setup()
	return &Webhook{VerifyToken: g.VerifyToken, AppSecret: g.AppSecret, PhoneID: g.API.PhoneID, Handle: g.onMessage, Logf: g.Logf}
}

// Run serves until ctx ends. There is no connection to keep: Meta calls Handler, so this only runs the engine.
func (g *Gateway) Run(ctx context.Context) error {
	g.setup()
	g.eng.Start(ctx)
	g.readyOnce.Do(func() { close(g.ready) })
	<-ctx.Done()
	g.eng.Wait(5 * time.Second)
	return ctx.Err()
}

// Send delivers text to a number. It is safe to call from other goroutines (the scheduler).
func (g *Gateway) Send(ctx context.Context, userID int64, text string) {
	g.setup()
	g.eng.Send(ctx, userID, text)
}

// SendFile delivers a kept file to a number as a document.
func (g *Gateway) SendFile(ctx context.Context, userID int64, name string, data []byte) error {
	g.setup()
	return g.API.SendDocument(ctx, number(userID), name, data)
}

// Selection reports the model profile and environment a chat has chosen, as names; "" means the default.
func (g *Gateway) Selection(userID int64) (profile, environment string) {
	g.setup()
	return g.eng.Selection(userID)
}

// remember says whether a message ID is new. Meta delivers a message again when it was slow to be answered.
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

func (g *Gateway) onMessage(m Message) {
	select {
	case <-g.ready:
	case <-time.After(10 * time.Second):
		return // the engine never started: Meta will send it again
	}
	uid, err := strconv.ParseInt(m.From, 10, 64)
	if err != nil || uid <= 0 || !g.remember(m.ID) {
		return // never "user 0", which a sloppy allowlist could contain
	}
	ctx := context.Background()
	switch m.Kind {
	case "text":
		if t := strings.TrimSpace(m.Text); t != "" {
			g.eng.Incoming(uid, uid, t)
		}
	case "interactive":
		go g.onReply(ctx, uid, m.Reply) // answering is a network call, and the webhook has others to deliver
	default:
		if g.Allowed[uid] { // a stranger gets nothing: anyone may write to the number
			g.eng.Send(ctx, uid, unsupported)
		}
	}
}

// onReply handles a button or list choice. The outcome is a new message: WhatsApp cannot rewrite the prompt.
func (g *Gateway) onReply(ctx context.Context, uid int64, id string) {
	if token, choice, ok := chat.ParseApproval(id); ok {
		decision, choice := g.eng.Decide(token, uid, uid, choice)
		switch decision {
		case chat.DecisionExpired:
			g.eng.Send(ctx, uid, chat.MsgExpired)
		case chat.DecisionForbidden:
			// Not an allowed number: say nothing, as for any other message from a stranger.
		case chat.DecisionAnswered:
			g.eng.Send(ctx, uid, chat.MsgAnswered)
		default:
			g.eng.Send(ctx, uid, chat.Verdict(choice))
		}
		return
	}
	if panelID, idx, ok := chat.ParseChoice(id); ok {
		g.eng.Incoming(uid, uid, chat.PickText(panelID, idx))
	}
}

// transport is WhatsApp as the chat engine sees it. A chat is a phone number.
type transport struct {
	api  *API
	next atomic.Int64
}

func (*transport) Service() string             { return "WhatsApp" }
func (*transport) MaxMessage() int             { return messageLimit }
func (*transport) EditInterval() time.Duration { return time.Hour } // never edited
func (*transport) Markdown() bool              { return true }
func (*transport) CommandPrefix() string       { return "/" }

// fresh returns an ID for a message. The engine wants a number to name a message by; Meta's are long strings, and nothing
// here ever needs to find one again, since a WhatsApp message cannot be edited.
func (t *transport) fresh() int64 { return t.next.Add(1) }

// Edit cannot change the message, so it says the new part as a message of its own: all the engine ever adds to a prompt
// it edits is a closing line ("Timed out, denied.") after a blank line.
func (t *transport) Edit(ctx context.Context, chatID, _ int64, text string) error {
	i := strings.LastIndex(text, "\n\n")
	if i < 0 {
		return nil
	}
	_, err := t.api.SendText(ctx, number(chatID), Format(strings.TrimSpace(text[i:])))
	return err
}

func (*transport) Classify(error) chat.EditOutcome { return chat.EditFailed }

// Typing does nothing: sending a typing indicator needs the message it answers, which the engine does not pass along.
func (*transport) Typing(context.Context, int64) error { return nil }

// short is the question put on a button message whose own text was too long for one, and went before it as a message.
const (
	allowQuestion  = "Allow it?"
	chooseQuestion = "Choose one:"
)

// interactive sends text with a menu. A message that has buttons holds at most 1024 characters, so a longer text goes
// first as an ordinary message and the buttons carry a short question.
func (t *transport) interactive(ctx context.Context, to, text, question string, send func(body string) (string, error)) error {
	body := text
	if utf8.RuneCountInString(body) > bodyLimit-16 {
		if _, err := t.api.SendText(ctx, to, text); err != nil {
			return err
		}
		body = question
	}
	_, err := send(body)
	return err
}

func (t *transport) Send(ctx context.Context, chatID int64, text string) (int64, error) {
	to, out := number(chatID), Format(text)
	if id, labels, ok := chat.ParseChoicePanel(text); ok && len(labels) <= 10 {
		var opts []Button
		for i, l := range labels {
			opts = append(opts, Button{ID: chat.ChoiceData(id, i), Title: l})
		}
		err := t.interactive(ctx, to, out, chooseQuestion, func(body string) (string, error) {
			if len(opts) <= 3 {
				return t.api.SendButtons(ctx, to, body, opts)
			}
			return t.api.SendList(ctx, to, body, opts)
		})
		return t.fresh(), err
	}
	_, err := t.api.SendText(ctx, to, out)
	return t.fresh(), err
}

func (t *transport) SendApproval(ctx context.Context, chatID int64, text, token string, always bool) (int64, error) {
	to := number(chatID)
	buttons := []Button{{ID: chat.ApprovalData(token, chat.ChoiceAllow), Title: "Allow"}}
	if always {
		buttons = append(buttons, Button{ID: chat.ApprovalData(token, chat.ChoiceAlways), Title: "Always"})
	}
	buttons = append(buttons, Button{ID: chat.ApprovalData(token, chat.ChoiceDeny), Title: "Deny"})
	err := t.interactive(ctx, to, Format(text), allowQuestion, func(body string) (string, error) {
		return t.api.SendButtons(ctx, to, body, buttons)
	})
	return t.fresh(), err
}
