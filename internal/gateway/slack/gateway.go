package slack

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"talaria/internal/agent"
	"talaria/internal/gateway/chat"
)

const (
	messageLimit = 3500 // Slack advises under 4000 characters in a message; leave headroom
	// chat.update allows about fifty a minute in a channel.
	editInterval = 2 * time.Second
)

// maxRemembered bounds the direct-message channels kept for people who are not on the allowlist: anyone may write to the bot.
var maxRemembered = 10000

// maxSeen bounds the event IDs remembered to spot an event Slack sends twice.
const maxSeen = 500

// Gateway connects Slack direct messages to agents. It holds a Socket Mode connection for events and hands them to a
// chat.Engine, which does the rest.
//
// Only direct messages from allowlisted people are served: messages in channels are ignored. With an empty allowlist it
// runs in setup mode: it never starts an agent and only tells people their member ID so it can be added.
type Gateway struct {
	API     *API
	Allowed map[int64]bool
	// BotID is the bot's own Slack user ID, so it never answers itself.
	BotID string
	// NewAgent builds a fresh conversation for a chat. approve must be installed as the agent's Approve func.
	NewAgent func(chatID int64, approve func(name, args string) bool) *agent.Agent
	Logf     func(format string, args ...any)

	ApprovalTimeout time.Duration // default 5m

	// Stream shows replies as they are written, by editing one message in place.
	Stream       bool
	EditInterval time.Duration // between edits of a streamed reply; default 2s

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

	// Backoff is the wait before reconnecting; tests replace it.
	Backoff func(attempt int) time.Duration

	once sync.Once
	eng  *chat.Engine
	tr   *transport

	seenMu sync.Mutex
	seen   map[string]bool
	order  []string
}

func (g *Gateway) setup() {
	g.once.Do(func() {
		g.tr = &transport{api: g.API, channels: map[int64]string{}, users: map[string]int64{}}
		g.eng = &chat.Engine{
			T: g.tr, Allowed: g.Allowed, NewAgent: g.NewAgent, Logf: g.Logf,
			ApprovalTimeout: g.ApprovalTimeout, Stream: g.Stream, EditInterval: g.EditInterval,
			Environment: g.Environment, Environments: g.Environments,
			Backends: g.Backends, Prefs: g.Prefs, Permissions: g.Permissions,
			Commands: g.Commands, OnUserMessage: g.OnUserMessage, Mention: g.Mention, StopBackground: g.StopBackground,
			MessagesPerMinute: g.MessagesPerMinute,
			HeldPath:          g.HeldPath, Destructive: g.Destructive, Agents: g.Agents,
		}
		if g.OutboxPath != "" {
			g.eng.Outbox = &chat.Outbox{Path: g.OutboxPath}
		}
		g.seen = map[string]bool{}
	})
}

func (g *Gateway) logf(format string, args ...any) {
	if g.Logf != nil {
		g.Logf(format, args...)
	}
}

// Run stays connected until ctx ends. It returns an error only when Slack says reconnecting cannot help.
func (g *Gateway) Run(ctx context.Context) error {
	g.setup()
	g.eng.Start(ctx)
	sock := &Socket{
		API: g.API, Logf: g.Logf, Backoff: g.Backoff,
		Handle: func(kind string, payload json.RawMessage) {
			switch kind {
			case "events_api":
				g.onEvent(payload)
			case "interactive":
				go g.onInteractive(ctx, payload) // answering is a network call; the connection must keep being read
			}
		},
	}
	err := sock.Run(ctx)
	g.eng.Wait(5 * time.Second)
	return err
}

// Send delivers text to a person's direct messages. It is safe to call from other goroutines (the scheduler), and
// works for someone who has not written to the bot since it started.
func (g *Gateway) Send(ctx context.Context, userID int64, text string) {
	g.setup()
	g.eng.Send(ctx, userID, text)
}

// SendFile delivers a kept file to a person's DMs.
func (g *Gateway) SendFile(ctx context.Context, userID int64, name string, data []byte) error {
	g.setup()
	ch, err := g.tr.channel(ctx, userID)
	if err != nil {
		return err
	}
	return g.API.UploadFile(ctx, ch, name, data)
}

// Selection reports the model profile and environment a chat has chosen, as names; "" means the default.
func (g *Gateway) Selection(userID int64) (profile, environment string) {
	g.setup()
	return g.eng.Selection(userID)
}

// remember says whether an event ID is new. Slack sends an event again when it was slow to be acknowledged.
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

// asCommand turns "!new" into "/new", the engine's form, for the commands it knows. Slack's own composer swallows a
// leading "/", so commands start with "!". Anything else is left alone, so "!important: ..." is just a message.
func asCommand(text string, known func(string) bool) string {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "!") {
		return text
	}
	word, _, _ := strings.Cut(text[1:], " ")
	if !known(strings.ToLower(word)) {
		return text
	}
	return "/" + text[1:]
}

type eventCallback struct {
	EventID string `json:"event_id"`
	Event   struct {
		Type        string `json:"type"`
		Subtype     string `json:"subtype"`
		ChannelType string `json:"channel_type"`
		Channel     string `json:"channel"`
		User        string `json:"user"`
		BotID       string `json:"bot_id"`
		Text        string `json:"text"`
	} `json:"event"`
}

func (g *Gateway) onEvent(payload json.RawMessage) {
	var cb eventCallback
	if json.Unmarshal(payload, &cb) != nil {
		return
	}
	ev := cb.Event
	// Only a person's plain message in a direct conversation: not a channel, an edit, a bot, or the bot itself.
	if ev.Type != "message" || ev.ChannelType != "im" || ev.Subtype != "" || ev.BotID != "" || ev.User == g.BotID || strings.TrimSpace(ev.Text) == "" {
		return
	}
	uid, ok := UserNumber(ev.User)
	if !ok || !g.remember(cb.EventID) {
		return
	}
	if g.Allowed[uid] {
		g.tr.learn(uid, ev.Channel)
	}
	g.eng.Incoming(uid, uid, asCommand(Plain(ev.Text), g.eng.HasCommand))
}

type interactive struct {
	Type string `json:"type"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Message struct {
		TS   string `json:"ts"`
		Text string `json:"text"`
	} `json:"message"`
	Actions []struct {
		Value string `json:"value"`
	} `json:"actions"`
}

func (g *Gateway) onInteractive(ctx context.Context, payload json.RawMessage) {
	var in interactive
	if json.Unmarshal(payload, &in) != nil || in.Type != "block_actions" || len(in.Actions) == 0 {
		return
	}
	uid, ok := UserNumber(in.User.ID)
	if !ok {
		return // never "user 0", which a sloppy allowlist could contain
	}
	value := in.Actions[0].Value
	prompt := in.Message.Text // what the message said, already in Slack's markup

	// verdict rewrites the prompt with the outcome, which also removes its buttons.
	verdict := func(line string) error {
		return g.API.UpdateMessage(ctx, in.Channel.ID, in.Message.TS, prompt+"\n\n"+line, []Block{Section(prompt + "\n\n" + line)})
	}
	tell := func(line string) error { return g.API.PostEphemeral(ctx, in.Channel.ID, in.User.ID, line) }

	var err error
	if token, choice, ok := chat.ParseApproval(value); ok {
		decision, choice := g.eng.Decide(token, uid, g.tr.userOf(in.Channel.ID), choice)
		switch decision {
		case chat.DecisionExpired:
			err = tell(chat.MsgExpired)
		case chat.DecisionForbidden:
			err = tell(chat.MsgNotAllowed)
		case chat.DecisionAnswered:
			err = tell(chat.MsgAnswered)
		default:
			err = verdict(chat.Verdict(choice))
		}
	} else if panelID, idx, ok := chat.ParseChoice(value); ok {
		g.eng.Incoming(uid, uid, chat.PickText(panelID, idx))
		err = verdict("Picked option " + strconv.Itoa(idx+1) + ".")
	}
	if err != nil {
		g.logf("slack: answering a button press failed: %v", err)
	}
}

// transport is Slack as the chat engine sees it. A chat is a person, and its messages go to the direct-message channel with them.
type transport struct {
	api *API

	mu       sync.Mutex
	channels map[int64]string // user number -> their DM channel with the bot
	users    map[string]int64 // channel ID -> user number
}

func (*transport) Service() string             { return "Slack" }
func (*transport) MaxMessage() int             { return messageLimit }
func (*transport) EditInterval() time.Duration { return editInterval }
func (*transport) Markdown() bool              { return true }
func (*transport) CommandPrefix() string       { return "!" }

// FormatID shows a person's number as the Slack member ID it came from.
func (*transport) FormatID(id int64) string { return UserID(id) }

func (t *transport) learn(user int64, channel string) {
	t.mu.Lock()
	if len(t.channels) < maxRemembered || t.channels[user] != "" {
		t.channels[user], t.users[channel] = channel, user
	}
	t.mu.Unlock()
}

// userOf says whose DM channel this is; 0 if it is not one we know.
func (t *transport) userOf(channel string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.users[channel]
}

// channel finds the DM channel with a person, opening it the first time.
func (t *transport) channel(ctx context.Context, user int64) (string, error) {
	t.mu.Lock()
	ch, ok := t.channels[user]
	t.mu.Unlock()
	if ok {
		return ch, nil
	}
	ch, err := t.api.OpenIM(ctx, UserID(user))
	if err != nil {
		return "", err
	}
	t.learn(user, ch)
	return ch, nil
}

// buttonsPerRow is how many buttons Slack allows in one row.
const buttonsPerRow = 5

func (t *transport) Send(ctx context.Context, chatID int64, text string) (int64, error) {
	ch, err := t.channel(ctx, chatID)
	if err != nil {
		return 0, err
	}
	out := Mrkdwn(text)
	var blocks []Block
	if id, labels, ok := chat.ParseChoicePanel(text); ok && len(labels) <= 10 {
		blocks = append(blocks, Section(out))
		var row []Element
		for i, l := range labels {
			row = append(row, Button(l, chat.ChoiceData(id, i), "primary"))
			if len(row) == buttonsPerRow {
				blocks, row = append(blocks, Actions(row...)), nil
			}
		}
		if len(row) > 0 {
			blocks = append(blocks, Actions(row...))
		}
	}
	ts, err := t.api.PostMessage(ctx, ch, out, blocks)
	if err != nil {
		return 0, err
	}
	return tsNumber(ts)
}

func (t *transport) Edit(ctx context.Context, chatID, msg int64, text string) error {
	ch, err := t.channel(ctx, chatID)
	if err != nil {
		return err
	}
	return t.api.UpdateMessage(ctx, ch, tsString(msg), Mrkdwn(text), nil)
}

func (*transport) Classify(err error) chat.EditOutcome {
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "message_not_found", "cant_update_message", "edit_window_closed":
			return chat.EditGone
		}
	}
	return chat.EditFailed
}

// Typing does nothing: Slack has no typing indicator for a bot in a direct message.
func (*transport) Typing(context.Context, int64) error { return nil }

func (t *transport) SendApproval(ctx context.Context, chatID int64, text, token string, always bool) (int64, error) {
	ch, err := t.channel(ctx, chatID)
	if err != nil {
		return 0, err
	}
	out := Mrkdwn(text)
	buttons := []Element{Button("Allow", chat.ApprovalData(token, chat.ChoiceAllow), "primary")}
	if always {
		buttons = append(buttons, Button("Always", chat.ApprovalData(token, chat.ChoiceAlways), ""))
	}
	buttons = append(buttons, Button("Deny", chat.ApprovalData(token, chat.ChoiceDeny), "danger"))
	ts, err := t.api.PostMessage(ctx, ch, out, []Block{Section(out), Actions(buttons...)})
	if err != nil {
		return 0, err
	}
	return tsNumber(ts)
}
