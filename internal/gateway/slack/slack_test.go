package slack

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"talaria/internal/agent"
	"talaria/internal/gateway/chat"
	"talaria/internal/provider"
	"talaria/internal/tool"
)

const (
	botUser   = "UBOT000001"
	aliceID   = "U01ALICE01"
	strangerI = "U09STRANGE"
)

// serverConn is the server end of a WebSocket: it reads masked frames and writes unmasked ones.
type serverConn struct {
	c  net.Conn
	br *bufio.Reader
	mu sync.Mutex
}

func upgrade(w http.ResponseWriter, r *http.Request) (*serverConn, error) {
	hj, ok := w.(http.Hijacker)
	if r.Header.Get("Upgrade") != "websocket" || !ok {
		http.Error(w, "not a websocket", http.StatusBadRequest)
		return nil, errors.New("not a websocket request")
	}
	c, brw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, err = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"))
	return &serverConn{c: c, br: brw.Reader}, err
}

// text reads the next text message from the client.
func (s *serverConn) text() ([]byte, error) {
	for {
		var h [2]byte
		if _, err := io.ReadFull(s.br, h[:]); err != nil {
			return nil, err
		}
		op, n := h[0]&0x0f, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			io.ReadFull(s.br, b[:])
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			io.ReadFull(s.br, b[:])
			n = binary.BigEndian.Uint64(b[:])
		}
		var key [4]byte
		io.ReadFull(s.br, key[:])
		p := make([]byte, n)
		if _, err := io.ReadFull(s.br, p); err != nil {
			return nil, err
		}
		for i := range p {
			p[i] ^= key[i%4]
		}
		switch op {
		case 0x1:
			return p, nil
		case 0x8:
			return nil, io.EOF
		}
	}
}

func (s *serverConn) write(op byte, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	hdr := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	default:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	}
	_, err := s.c.Write(append(hdr, payload...))
	return err
}

func (s *serverConn) send(v any) error {
	raw, _ := json.Marshal(v)
	return s.write(0x1, raw)
}

// call is one Web API request the bot made.
type call struct {
	Method string
	Auth   string
	Body   map[string]any
}

// fakeSlack is Slack's Web API and Socket Mode in one server. It records what the bot does and lets a test play people.
type fakeSlack struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	calls    []call
	conn     *serverConn
	conns    int
	acks     []string
	nextTS   int
	openFail string // an error word apps.connections.open answers with
	uploaded []string
}

func newFakeSlack(t *testing.T) *fakeSlack {
	f := &fakeSlack{t: t, nextTS: 1700000000}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlack) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ws" {
		f.socket(w, r)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/upload/F1" {
		f.mu.Lock()
		f.uploaded = append(f.uploaded, string(raw))
		f.mu.Unlock()
		return
	}
	method := strings.TrimPrefix(r.URL.Path, "/")
	body := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		json.Unmarshal(raw, &body)
	} else {
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		r.ParseForm()
		for k, v := range r.Form {
			body[k] = v[0]
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, call{Method: method, Auth: r.Header.Get("Authorization"), Body: body})
	openFail := f.openFail
	f.nextTS++
	ts := fmt.Sprintf("%d.000100", f.nextTS)
	url := "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws"
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	switch method {
	case "auth.test":
		fmt.Fprintf(w, `{"ok":true,"user_id":%q,"user":"talbot","team":"T1"}`, botUser)
	case "apps.connections.open":
		if openFail != "" {
			fmt.Fprintf(w, `{"ok":false,"error":%q}`, openFail)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"url":%q}`, url)
	case "conversations.open":
		fmt.Fprintf(w, `{"ok":true,"channel":{"id":"D-%v"}}`, body["users"])
	case "chat.postMessage":
		fmt.Fprintf(w, `{"ok":true,"ts":%q,"channel":%q}`, ts, body["channel"])
	case "chat.update", "chat.postEphemeral", "files.completeUploadExternal":
		w.Write([]byte(`{"ok":true}`))
	case "files.getUploadURLExternal":
		fmt.Fprintf(w, `{"ok":true,"upload_url":%q,"file_id":"F1"}`, f.srv.URL+"/upload/F1")
	default:
		f.t.Errorf("unexpected Web API method %s", method)
		w.Write([]byte(`{"ok":false,"error":"unknown_method"}`))
	}
}

func (f *fakeSlack) socket(w http.ResponseWriter, r *http.Request) {
	c, err := upgrade(w, r)
	if err != nil {
		return
	}
	defer c.c.Close()
	f.mu.Lock()
	f.conn = c
	f.conns++
	f.mu.Unlock()
	c.send(map[string]any{"type": "hello", "num_connections": 1})
	for {
		raw, err := c.text()
		if err != nil {
			return
		}
		var m map[string]string
		json.Unmarshal(raw, &m)
		f.mu.Lock()
		f.acks = append(f.acks, m["envelope_id"])
		f.mu.Unlock()
	}
}

func (f *fakeSlack) connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conn != nil
}

// push delivers an envelope to the bot.
func (f *fakeSlack) push(kind, id string, payload any) {
	f.t.Helper()
	f.waitFor("the bot to connect", f.connected)
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	if err := c.send(map[string]any{"type": kind, "envelope_id": id, "payload": payload, "accepts_response_payload": false}); err != nil {
		f.t.Fatalf("push: %v", err)
	}
}

var eventSeq atomic.Int32

// dm plays a person writing to the bot.
func (f *fakeSlack) dm(user, text string) {
	f.t.Helper()
	n := eventSeq.Add(1)
	f.push("events_api", fmt.Sprintf("env-%d", n), map[string]any{"type": "event_callback", "event_id": fmt.Sprintf("Ev%d", n),
		"event": map[string]any{"type": "message", "channel_type": "im", "channel": "D-" + user, "user": user, "text": text, "ts": "1.000001"}})
}

// press plays a person pressing a button on a message.
func (f *fakeSlack) press(user, channel, value, text string) {
	f.t.Helper()
	f.push("interactive", "env-press-"+value, map[string]any{"type": "block_actions",
		"user": map[string]any{"id": user}, "channel": map[string]any{"id": channel},
		"message": map[string]any{"ts": "1700000001.000100", "text": text},
		"actions": []any{map[string]any{"action_id": value, "value": value}}})
}

func (f *fakeSlack) callsTo(method string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeSlack) texts() []string {
	var out []string
	for _, c := range f.callsTo("chat.postMessage") {
		out = append(out, fmt.Sprint(c.Body["text"]))
	}
	return out
}

func (f *fakeSlack) waitFor(desc string, cond func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.t.Fatalf("timed out waiting for %s; sent=%q", desc, f.texts())
}

func (f *fakeSlack) sawText(sub string) bool {
	for _, s := range f.texts() {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// buttonsOf lists the values of the buttons a posted message carries.
func buttonsOf(c call) []string {
	var out []string
	blocks, _ := c.Body["blocks"].([]any)
	for _, b := range blocks {
		elements, _ := b.(map[string]any)["elements"].([]any) // a section has none
		for _, e := range elements {
			out = append(out, e.(map[string]any)["value"].(string))
		}
	}
	return out
}

func (f *fakeSlack) promptWithButtons() call {
	f.t.Helper()
	var found call
	f.waitFor("a message with buttons", func() bool {
		for _, c := range f.callsTo("chat.postMessage") {
			if len(buttonsOf(c)) > 0 {
				found = c
				return true
			}
		}
		return false
	})
	return found
}

type scripted struct {
	mu      sync.Mutex
	replies []provider.Message
}

func (s *scripted) Chat(context.Context, provider.Request) (provider.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.replies) == 0 {
		return provider.Message{Role: provider.RoleAssistant, Content: "ok"}, nil
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r, nil
}

func echoAgent(p provider.Provider, calls *atomic.Int32) func(int64, func(string, string) bool) *agent.Agent {
	return func(_ int64, approve func(string, string) bool) *agent.Agent {
		calls.Add(1)
		reg := tool.NewRegistry()
		tool.RegisterBuiltins(reg)
		return &agent.Agent{Provider: p, Model: "m", Tools: reg, Approve: approve}
	}
}

func start(t *testing.T, f *fakeSlack, allowed []string, newAgent func(int64, func(string, string) bool) *agent.Agent, opts ...func(*Gateway)) *Gateway {
	api := NewAPI("xoxb-test-bot-token", "xapp-test-app-token")
	api.Base = f.srv.URL
	set, err := UsersFrom(allowed)
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{API: api, Allowed: set, BotID: botUser, NewAgent: newAgent, ApprovalTimeout: 2 * time.Second, Logf: t.Logf,
		Backoff: func(int) time.Duration { return 10 * time.Millisecond }}
	for _, opt := range opts {
		opt(g)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("the gateway did not stop")
		}
	})
	return g
}

func TestIDsRoundTrip(t *testing.T) {
	for _, id := range []string{"U01ABC2DEF", "UBOT000001", "W012A3BCD4E", "U0ABCDEFGHIJ", "UZZZZZZZZZZZ"} {
		n, ok := UserNumber(id)
		if !ok || n <= 0 || UserID(n) != id {
			t.Errorf("%s -> %d %v -> %s", id, n, ok, UserID(n))
		}
	}
	for _, bad := range []string{"", "u01abc2def", "C01ABC2DEF", "U1", "U01ABC2DEFGHI", "U01-BC2DEF", "D01ABC2DEF"} {
		if _, ok := UserNumber(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, ts := range []string{"1700000000.123456", "1.000001", "1700000000.000000"} {
		n, err := tsNumber(ts)
		if err != nil || tsString(n) != ts {
			t.Errorf("%s -> %d %v -> %s", ts, n, err, tsString(n))
		}
	}
	if _, err := tsNumber("tomorrow"); err == nil {
		t.Error("a bad ts was read")
	}
	got, err := ParseUsers("U01ABC2DEF, u02abc2def\nW03ABC2DEF")
	if err != nil || len(got) != 3 {
		t.Errorf("%v %v", got, err)
	}
	if _, err := ParseUsers("U01ABC2DEF, someone"); err == nil || !strings.Contains(err.Error(), "someone") {
		t.Errorf("a bad ID: %v", err)
	}
}

func TestMarkupConversion(t *testing.T) {
	for in, want := range map[string]string{
		"**bold** and __also__":                  "*bold* and *also*",
		"# A heading":                            "*A heading*",
		"- one\n- two":                           "• one\n• two",
		"see [the docs](https://x.io/a?b=1&c=2)": "see <https://x.io/a?b=1&amp;c=2|the docs>",
		"a < b && c > d":                         "a &lt; b &amp;&amp; c &gt; d",
		"use `**x** <y>` here **now**":           "use `**x** &lt;y&gt;` here *now*",
		"```\n**not bold** <tag>\n```\n**bold**": "```\n**not bold** &lt;tag&gt;\n```\n*bold*",
		"an unclosed `tick **b**":                "an unclosed `tick *b*",
	} {
		if got := Mrkdwn(in); got != want {
			t.Errorf("Mrkdwn(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"read <https://x.io/a|this> and <https://y.io>": "read this (https://x.io/a) and https://y.io",
		"1 &lt; 2 &amp;&amp; 3 &gt; 2":                  "1 < 2 && 3 > 2",
		"mail <mailto:a@b.io|Ann>":                      "mail Ann (a@b.io)",
		"<@U123ABC456> hello":                           "<@U123ABC456> hello",
	} {
		if got := Plain(in); got != want {
			t.Errorf("Plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOnlyDirectMessagesFromAllowedPeopleAreServed(t *testing.T) {
	f := newFakeSlack(t)
	var calls atomic.Int32
	start(t, f, []string{aliceID}, echoAgent(&scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: "hello **back**"}}}, &calls))

	f.dm(strangerI, "hack the planet") // a stranger: ignored silently
	f.dm(strangerI, "!whoami")         // a stranger may learn their own ID
	f.waitFor("the stranger's ID", func() bool { return f.sawText("Your Slack user ID is " + strangerI) })
	if !f.sawText("TALARIA_SLACK_ALLOWED_USERS") {
		t.Errorf("the stranger is not told where the owner adds them: %q", f.texts())
	}
	// Not a plain message from a person: a channel, an edit, a bot, the bot itself. None starts an agent.
	f.push("events_api", "e1", map[string]any{"event_id": "EvA", "event": map[string]any{"type": "message", "channel_type": "channel", "channel": "C1", "user": aliceID, "text": "in a channel"}})
	f.push("events_api", "e2", map[string]any{"event_id": "EvB", "event": map[string]any{"type": "message", "subtype": "message_changed", "channel_type": "im", "channel": "D1", "user": aliceID, "text": "edited"}})
	f.push("events_api", "e3", map[string]any{"event_id": "EvC", "event": map[string]any{"type": "message", "channel_type": "im", "channel": "D1", "user": aliceID, "bot_id": "B1", "text": "from a bot"}})
	f.push("events_api", "e4", map[string]any{"event_id": "EvD", "event": map[string]any{"type": "message", "channel_type": "im", "channel": "D1", "user": botUser, "text": "my own words"}})

	f.dm(aliceID, "hello")
	f.waitFor("the answer", func() bool { return f.sawText("hello *back*") }) // Markdown became Slack's markup
	if calls.Load() != 1 {
		t.Errorf("%d conversations were started, want only alice's", calls.Load())
	}
	// It wrote to alice in the DM channel Slack named for her, and every envelope was acknowledged.
	for _, c := range f.callsTo("chat.postMessage") {
		if strings.Contains(fmt.Sprint(c.Body["text"]), "hello *back*") && c.Body["channel"] != "D-"+aliceID {
			t.Errorf("answered into %v", c.Body["channel"])
		}
		if c.Auth != "Bearer xoxb-test-bot-token" {
			t.Errorf("sent with %q", c.Auth)
		}
	}
	f.waitFor("every envelope acknowledged", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.acks) >= 7 })
}

func TestAnEventSlackSendsTwiceIsHandledOnce(t *testing.T) {
	f := newFakeSlack(t)
	var calls atomic.Int32
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: "one"}, {Role: provider.RoleAssistant, Content: "two"}}}
	start(t, f, []string{aliceID}, echoAgent(p, &calls))
	ev := map[string]any{"type": "event_callback", "event_id": "EvSAME", "event": map[string]any{"type": "message", "channel_type": "im", "channel": "D1", "user": aliceID, "text": "hi"}}
	f.push("events_api", "r1", ev)
	f.push("events_api", "r2", ev) // the same event, retried
	f.waitFor("an answer", func() bool { return f.sawText("one") })
	time.Sleep(150 * time.Millisecond)
	if f.sawText("two") {
		t.Errorf("the retried event ran again: %q", f.texts())
	}
}

func TestACommandStartsWithABang(t *testing.T) {
	f := newFakeSlack(t)
	var calls atomic.Int32
	start(t, f, []string{aliceID}, echoAgent(&scripted{}, &calls))
	f.dm(aliceID, "!new")
	f.waitFor("the reply", func() bool { return f.sawText("Started a new conversation.") })
	f.dm(aliceID, "!whoami")
	f.waitFor("the member ID", func() bool { return f.sawText("Your Slack user ID is " + aliceID + ".") })
	if calls.Load() != 0 {
		t.Error("a command started a conversation")
	}
}

func TestApprovalsAreButtons(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allow   bool
		verdict string
	}{{"allow", true, "Allowed."}, {"deny", false, "Denied."}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSlack(t)
			target := filepath.Join(t.TempDir(), "out.txt")
			args, _ := json.Marshal(map[string]string{"path": target, "content": "hi"})
			p := &scripted{replies: []provider.Message{
				{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "write_file", Arguments: string(args)}}},
				{Role: provider.RoleAssistant, Content: "finished"},
			}}
			var calls atomic.Int32
			start(t, f, []string{aliceID}, echoAgent(p, &calls))

			f.dm(aliceID, "write the file")
			prompt := f.promptWithButtons()
			buttons := buttonsOf(prompt)
			var token string
			var allow, deny string
			for _, b := range buttons {
				tk, choice, ok := chat.ParseApproval(b)
				if !ok {
					t.Fatalf("a button carries %q", b)
				}
				token = tk
				if choice == chat.ChoiceAllow {
					allow = b
				}
				if choice == chat.ChoiceDeny {
					deny = b
				}
			}
			if token == "" || allow == "" || deny == "" || len(buttons) != 2 {
				t.Fatalf("buttons %v", buttons)
			}
			press := deny
			if tc.allow {
				press = allow
			}
			text := fmt.Sprint(prompt.Body["text"])
			f.press(aliceID, "D-"+aliceID, press, text)

			f.waitFor("the verdict", func() bool {
				for _, u := range f.callsTo("chat.update") {
					if strings.Contains(fmt.Sprint(u.Body["text"]), tc.verdict) {
						return true
					}
				}
				return false
			})
			u := f.callsTo("chat.update")[0]
			if blocks, _ := u.Body["blocks"].([]any); len(blocks) != 1 || blocks[0].(map[string]any)["type"] != "section" {
				t.Errorf("the prompt still has its buttons: %v", u.Body["blocks"])
			}
			if u.Body["channel"] != "D-"+aliceID || u.Body["ts"] != "1700000001.000100" {
				t.Errorf("updated %v %v", u.Body["channel"], u.Body["ts"])
			}
			f.waitFor("the final reply", func() bool { return f.sawText("finished") })
			_, err := os.Stat(target)
			if (err == nil) != tc.allow {
				t.Errorf("file written = %v, want %v", err == nil, tc.allow)
			}
		})
	}
}

func TestOnlyTheirOwnApprovalCanBePressed(t *testing.T) {
	f := newFakeSlack(t)
	args, _ := json.Marshal(map[string]string{"path": filepath.Join(t.TempDir(), "x"), "content": "hi"})
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "write_file", Arguments: string(args)}}}}}
	var calls atomic.Int32
	start(t, f, []string{aliceID}, echoAgent(p, &calls))
	f.dm(aliceID, "write")
	prompt := f.promptWithButtons()
	f.press(strangerI, "D-"+aliceID, buttonsOf(prompt)[0], "x") // someone else presses Allow
	f.waitFor("a private refusal", func() bool { return len(f.callsTo("chat.postEphemeral")) > 0 })
	e := f.callsTo("chat.postEphemeral")[0]
	if e.Body["user"] != strangerI || e.Body["text"] != chat.MsgNotAllowed {
		t.Errorf("%v", e.Body)
	}
	if len(f.callsTo("chat.update")) != 0 {
		t.Error("the prompt was changed by someone who may not answer it")
	}
}

func TestChoiceButtons(t *testing.T) {
	f := newFakeSlack(t)
	panel := "question bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb:\nWhen? (pick one, 2 options — reply with the number or name):\n1. Morning\n2. Afternoon"
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: panel}, {Role: provider.RoleAssistant, Content: "got it"}}}
	var calls atomic.Int32
	start(t, f, []string{aliceID}, echoAgent(p, &calls))
	f.dm(aliceID, "when should we go?")
	prompt := f.promptWithButtons()
	if b := buttonsOf(prompt); len(b) != 2 || b[1] != chat.ChoiceData("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 1) {
		t.Fatalf("buttons %v", b)
	}
	f.press(aliceID, "D-"+aliceID, buttonsOf(prompt)[1], fmt.Sprint(prompt.Body["text"]))
	f.waitFor("the answer to the pick", func() bool { return f.sawText("got it") })
	f.waitFor("the prompt to be rewritten", func() bool {
		u := f.callsTo("chat.update")
		return len(u) > 0 && strings.Contains(fmt.Sprint(u[0].Body["text"]), "Picked option 2.")
	})
}

func TestStreamedRepliesAreEditedInPlace(t *testing.T) {
	f := newFakeSlack(t)
	var calls atomic.Int32
	long := strings.Repeat("word ", 80)
	start(t, f, []string{aliceID}, func(id int64, approve func(string, string) bool) *agent.Agent {
		a := echoAgent(&scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: long}}}, &calls)(id, approve)
		a.Provider = streamer{long}
		return a
	}, func(g *Gateway) { g.Stream, g.EditInterval = true, 20*time.Millisecond })
	f.dm(aliceID, "go")
	f.waitFor("the finished reply", func() bool {
		for _, u := range f.callsTo("chat.update") {
			if strings.TrimSpace(fmt.Sprint(u.Body["text"])) == strings.TrimSpace(long) {
				return true
			}
		}
		return false
	})
}

type streamer struct{ text string }

func (s streamer) Chat(ctx context.Context, req provider.Request) (provider.Message, error) {
	if req.OnText != nil {
		for _, w := range strings.SplitAfter(s.text, " ") {
			req.OnText(w)
			time.Sleep(time.Millisecond)
		}
	}
	return provider.Message{Role: provider.RoleAssistant, Content: s.text}, nil
}

func TestSendAndSendFileOpenTheDMFirst(t *testing.T) {
	f := newFakeSlack(t)
	var calls atomic.Int32
	g := start(t, f, []string{aliceID}, echoAgent(&scripted{}, &calls))
	n, _ := UserNumber(aliceID)
	g.Send(context.Background(), n, "a scheduled result")
	f.waitFor("the message", func() bool { return f.sawText("a scheduled result") })
	if opens := f.callsTo("conversations.open"); len(opens) != 1 || opens[0].Body["users"] != aliceID {
		t.Errorf("opened %v", opens)
	}
	if err := g.SendFile(context.Background(), n, "report.txt", []byte("the report")); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	up := append([]string(nil), f.uploaded...)
	f.mu.Unlock()
	if len(up) != 1 || up[0] != "the report" {
		t.Errorf("uploaded %q", up)
	}
	done := f.callsTo("files.completeUploadExternal")
	if len(done) != 1 || done[0].Body["channel_id"] != "D-"+aliceID || !strings.Contains(fmt.Sprint(done[0].Body["files"]), `"F1"`) {
		t.Errorf("completed %v", done)
	}
	if got := f.callsTo("files.getUploadURLExternal")[0].Body; got["filename"] != "report.txt" || got["length"] != "10" {
		t.Errorf("upload slot asked for %v", got)
	}
}

func TestTheSocketReconnectsWhenSlackAsksAndStopsOnABadToken(t *testing.T) {
	f := newFakeSlack(t)
	api := NewAPI("xoxb-b", "xapp-a")
	api.Base = f.srv.URL
	var got atomic.Int32
	s := &Socket{API: api, Logf: t.Logf, Backoff: func(int) time.Duration { return 5 * time.Millisecond },
		Handle: func(kind string, payload json.RawMessage) { got.Add(1) }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	f.push("events_api", "a", map[string]any{})
	f.waitFor("the first event", func() bool { return got.Load() == 1 })
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	c.send(map[string]any{"type": "disconnect", "reason": "refresh_requested"})
	f.waitFor("a second connection", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.conns >= 2 && f.conn != c })
	f.push("events_api", "b", map[string]any{})
	f.waitFor("an event on the new connection", func() bool { return got.Load() == 2 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("stopped with %v", err)
	}

	f.mu.Lock()
	f.openFail = "invalid_auth"
	f.mu.Unlock()
	err := (&Socket{API: api, Backoff: func(int) time.Duration { return time.Millisecond }}).Run(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) || !ae.Fatal() || ae.Code != "invalid_auth" {
		t.Errorf("a refused token: %v", err)
	}
	if app := f.callsTo("apps.connections.open"); app[0].Auth != "Bearer xapp-a" {
		t.Errorf("the connection was asked for with %q", app[0].Auth)
	}
}

func TestAPIErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.update":
			w.Write([]byte(`{"ok":false,"error":"message_not_found"}`))
		case "/chat.postMessage":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.Write([]byte(`not json`))
		}
	}))
	defer srv.Close()
	api := NewAPI("t", "a")
	api.Base = srv.URL
	tr := &transport{api: api, channels: map[int64]string{1: "D1"}, users: map[string]int64{}}
	err := tr.Edit(context.Background(), 1, 1700000000000100, "x")
	if tr.Classify(err) != chat.EditGone {
		t.Errorf("a vanished message is %v for %v", tr.Classify(err), err)
	}
	_, err = tr.Send(context.Background(), 1, "x")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != "ratelimited" || ae.RetryAfter != 7*time.Second || tr.Classify(err) != chat.EditFailed {
		t.Errorf("rate limit: %v", err)
	}
	if _, err := api.AuthTest(context.Background()); err == nil {
		t.Error("an answer that is not JSON was accepted")
	}
}
