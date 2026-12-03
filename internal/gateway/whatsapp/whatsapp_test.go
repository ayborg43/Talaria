package whatsapp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	phoneID  = "109876543210"
	secret   = "s3cret-app-secret"
	verify   = "my-verify-token"
	alice    = int64(2348012345678)
	stranger = int64(14155550123)
)

// sentMsg is one message the bot asked Meta to deliver.
type sentMsg struct {
	To   string
	Type string
	Text string // the words of a text message, or the body of an interactive one
	// Interactive messages:
	Kind    string   // "button" or "list"
	Buttons []Button // button replies, or list rows
	File    string   // a document's filename
}

// fakeMeta is the Graph API. It records what the bot sends.
type fakeMeta struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	sent     []sentMsg
	media    []string // uploaded files' contents
	mediaMIM []string
	next     int
	failWith string // a JSON error body every send answers with
	failCode int
}

func newFakeMeta(t *testing.T) *fakeMeta {
	f := &fakeMeta{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMeta) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"Invalid OAuth access token.","code":190}}`))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == "GET" && r.URL.Path == "/"+phoneID:
		w.Write([]byte(`{"verified_name":"Talaria Bot","display_phone_number":"+1 555 000 1111"}`))
	case r.Method == "POST" && r.URL.Path == "/"+phoneID+"/media":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			f.t.Errorf("media: %v", err)
		}
		file, _, _ := r.FormFile("file")
		raw, _ := io.ReadAll(file)
		f.media = append(f.media, string(raw))
		f.mediaMIM = append(f.mediaMIM, r.FormValue("type"))
		w.Write([]byte(`{"id":"MEDIA1"}`))
	case r.Method == "POST" && r.URL.Path == "/"+phoneID+"/messages":
		if f.failWith != "" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(f.failWith))
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["messaging_product"] != "whatsapp" {
			f.t.Errorf("no messaging_product: %v", body)
		}
		m := sentMsg{To: fmt.Sprint(body["to"]), Type: fmt.Sprint(body["type"])}
		switch m.Type {
		case "text":
			m.Text = body["text"].(map[string]any)["body"].(string)
		case "document":
			m.File = body["document"].(map[string]any)["filename"].(string)
			if body["document"].(map[string]any)["id"] != "MEDIA1" {
				f.t.Errorf("the document does not use the uploaded media: %v", body)
			}
		case "interactive":
			in := body["interactive"].(map[string]any)
			m.Kind, m.Text = in["type"].(string), in["body"].(map[string]any)["text"].(string)
			action := in["action"].(map[string]any)
			if m.Kind == "button" {
				for _, b := range action["buttons"].([]any) {
					rep := b.(map[string]any)["reply"].(map[string]any)
					m.Buttons = append(m.Buttons, Button{ID: rep["id"].(string), Title: rep["title"].(string)})
				}
			} else {
				for _, s := range action["sections"].([]any) {
					for _, row := range s.(map[string]any)["rows"].([]any) {
						rr := row.(map[string]any)
						m.Buttons = append(m.Buttons, Button{ID: rr["id"].(string), Title: rr["title"].(string)})
					}
				}
			}
		}
		f.sent = append(f.sent, m)
		f.next++
		fmt.Fprintf(w, `{"messages":[{"id":"wamid.%d"}]}`, f.next)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeMeta) messages() []sentMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMsg(nil), f.sent...)
}

func (f *fakeMeta) texts() []string {
	var out []string
	for _, m := range f.messages() {
		out = append(out, m.Text)
	}
	return out
}

func (f *fakeMeta) saw(sub string) bool {
	for _, s := range f.texts() {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func (f *fakeMeta) waitFor(desc string, cond func() bool) {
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

func (f *fakeMeta) withButtons() sentMsg {
	f.t.Helper()
	var found sentMsg
	f.waitFor("a message with buttons", func() bool {
		for _, m := range f.messages() {
			if len(m.Buttons) > 0 {
				found = m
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

// rig is a gateway against the fake, with the webhook Meta would call.
type rig struct {
	t *testing.T
	f *fakeMeta
	g *Gateway
	h http.Handler
}

func newRig(t *testing.T, newAgent func(int64, func(string, string) bool) *agent.Agent, opts ...func(*Gateway)) *rig {
	f := newFakeMeta(t)
	api := NewAPI("tok", phoneID)
	api.Base = f.srv.URL
	g := &Gateway{API: api, Allowed: map[int64]bool{alice: true}, VerifyToken: verify, AppSecret: secret, NewAgent: newAgent,
		ApprovalTimeout: 2 * time.Second, Logf: t.Logf}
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
	return &rig{t: t, f: f, g: g, h: g.Handler()}
}

var msgSeq atomic.Int32

// deliver plays Meta calling the webhook with a correctly signed event.
func (r *rig) deliver(phone string, msgs ...map[string]any) *httptest.ResponseRecorder {
	r.t.Helper()
	body, _ := json.Marshal(map[string]any{"object": "whatsapp_business_account", "entry": []any{map[string]any{"id": "WABA", "changes": []any{map[string]any{
		"field": "messages", "value": map[string]any{"messaging_product": "whatsapp", "metadata": map[string]any{"phone_number_id": phone}, "messages": msgs}}}}}})
	return r.call(body, sign(body, secret))
}

func (r *rig) call(body []byte, signature string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/whatsapp/webhook", bytes.NewReader(body))
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

func sign(body []byte, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func textMsg(from int64, text string) map[string]any {
	return map[string]any{"from": fmt.Sprint(from), "id": fmt.Sprintf("wamid.in%d", msgSeq.Add(1)), "type": "text", "text": map[string]any{"body": text}}
}

func replyMsg(from int64, id string) map[string]any {
	return map[string]any{"from": fmt.Sprint(from), "id": fmt.Sprintf("wamid.in%d", msgSeq.Add(1)), "type": "interactive",
		"interactive": map[string]any{"type": "button_reply", "button_reply": map[string]any{"id": id, "title": "x"}}}
}

func (r *rig) say(from int64, text string) {
	r.t.Helper()
	if rec := r.deliver(phoneID, textMsg(from, text)); rec.Code != 200 {
		r.t.Fatalf("the webhook answered %d", rec.Code)
	}
}

func TestMetaVerifiesTheWebhook(t *testing.T) {
	rig := newRig(t, echoAgent(&scripted{}, new(atomic.Int32)))
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		rig.h.ServeHTTP(rec, httptest.NewRequest("GET", "/whatsapp/webhook?"+q, nil))
		return rec
	}
	if rec := get("hub.mode=subscribe&hub.verify_token=" + verify + "&hub.challenge=1158201444"); rec.Code != 200 || rec.Body.String() != "1158201444" {
		t.Errorf("a right token: %d %q", rec.Code, rec.Body.String())
	}
	for _, q := range []string{
		"hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=1",
		"hub.mode=subscribe&hub.challenge=1",
		"hub.mode=unsubscribe&hub.verify_token=" + verify + "&hub.challenge=1",
		"",
	} {
		if rec := get(q); rec.Code != http.StatusForbidden || rec.Body.String() == "1" {
			t.Errorf("%q: %d %q", q, rec.Code, rec.Body.String())
		}
	}
	// With no verify token configured nothing verifies, not even an empty one.
	w := &Webhook{}
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, httptest.NewRequest("GET", "/?hub.mode=subscribe&hub.verify_token=&hub.challenge=1", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("an empty token verified: %d", rec.Code)
	}
}

func TestOnlyCallsSignedByMetaAreBelieved(t *testing.T) {
	var calls atomic.Int32
	rig := newRig(t, echoAgent(&scripted{}, &calls))
	body, _ := json.Marshal(map[string]any{"entry": []any{map[string]any{"changes": []any{map[string]any{"value": map[string]any{
		"metadata": map[string]any{"phone_number_id": phoneID}, "messages": []any{textMsg(alice, "hello")}}}}}}})
	for name, sig := range map[string]string{
		"no signature":    "",
		"the wrong key":   sign(body, "not-the-secret"),
		"not hex":         "sha256=zzzz",
		"no prefix":       strings.TrimPrefix(sign(body, secret), "sha256="),
		"another body":    sign([]byte("other"), secret),
		"an empty digest": "sha256=",
	} {
		if rec := rig.call(body, sig); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != 0 || len(rig.f.messages()) != 0 {
		t.Error("a call that was not signed by Meta started work")
	}
	if rec := rig.call(body, sign(body, secret)); rec.Code != 200 {
		t.Errorf("the signed call: %d", rec.Code)
	}
	rig.f.waitFor("the answer", func() bool { return rig.f.saw("ok") })

	// With no app secret configured nothing can be checked, so nothing is believed, whatever it is signed with.
	open := &Webhook{VerifyToken: verify, Handle: func(Message) { t.Error("a call was believed with no secret") }}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/", bytes.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", sign(body, ""))
	open.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("no secret: %d", rec.Code)
	}
	if rec := httptest.NewRecorder(); true {
		rig.h.ServeHTTP(rec, httptest.NewRequest("PUT", "/", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("PUT: %d", rec.Code)
		}
	}
}

func TestOnlyAllowedNumbersAreServed(t *testing.T) {
	var calls atomic.Int32
	rig := newRig(t, echoAgent(&scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: "hello **back**"}}}, &calls))

	rig.say(stranger, "hack the planet") // ignored silently
	rig.say(stranger, "/whoami")         // may learn their own number
	rig.f.waitFor("the stranger's number", func() bool { return rig.f.saw("Your WhatsApp user ID is 14155550123") })
	if !rig.f.saw("TALARIA_WHATSAPP_ALLOWED_USERS") {
		t.Errorf("the stranger is not told where the owner adds them: %q", rig.f.texts())
	}
	rig.say(alice, "hello")
	rig.f.waitFor("the answer", func() bool { return rig.f.saw("hello *back*") }) // Markdown became WhatsApp's
	if calls.Load() != 1 {
		t.Errorf("%d conversations started, want only alice's", calls.Load())
	}
	for _, m := range rig.f.messages() {
		if strings.Contains(m.Text, "hello *back*") && m.To != fmt.Sprint(alice) {
			t.Errorf("answered %s", m.To)
		}
	}
}

func TestAMessageMetaDeliversTwiceRunsOnce(t *testing.T) {
	var calls atomic.Int32
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: "one"}, {Role: provider.RoleAssistant, Content: "two"}}}
	rig := newRig(t, echoAgent(p, &calls))
	m := textMsg(alice, "hi")
	rig.deliver(phoneID, m)
	rig.deliver(phoneID, m) // the same message, retried
	rig.f.waitFor("an answer", func() bool { return rig.f.saw("one") })
	time.Sleep(150 * time.Millisecond)
	if rig.f.saw("two") {
		t.Errorf("the retried message ran again: %q", rig.f.texts())
	}
}

func TestEventsForAnotherNumberAreDropped(t *testing.T) {
	var calls atomic.Int32
	rig := newRig(t, echoAgent(&scripted{}, &calls))
	rig.deliver("999000111", textMsg(alice, "meant for a different number"))
	time.Sleep(150 * time.Millisecond)
	if calls.Load() != 0 || len(rig.f.messages()) != 0 {
		t.Error("an event for another number was served")
	}
}

func TestWhatIsNotWordsIsSaidSo(t *testing.T) {
	var calls atomic.Int32
	rig := newRig(t, echoAgent(&scripted{}, &calls))
	img := func(from int64) map[string]any {
		return map[string]any{"from": fmt.Sprint(from), "id": fmt.Sprintf("wamid.in%d", msgSeq.Add(1)), "type": "image"}
	}
	rig.deliver(phoneID, img(stranger))
	rig.deliver(phoneID, img(alice))
	rig.f.waitFor("the explanation", func() bool { return rig.f.saw(unsupported) })
	time.Sleep(100 * time.Millisecond)
	if n := len(rig.f.messages()); n != 1 || rig.f.messages()[0].To != fmt.Sprint(alice) {
		t.Errorf("a stranger's picture was answered, or alice's was not: %+v", rig.f.messages())
	}
}

func TestApprovalsAreButtons(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allow   bool
		verdict string
	}{{"allow", true, "Allowed."}, {"deny", false, "Denied."}} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "out.txt")
			args, _ := json.Marshal(map[string]string{"path": target, "content": "hi"})
			p := &scripted{replies: []provider.Message{
				{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "write_file", Arguments: string(args)}}},
				{Role: provider.RoleAssistant, Content: "finished"},
			}}
			rig := newRig(t, echoAgent(p, new(atomic.Int32)))
			rig.say(alice, "write the file")
			prompt := rig.f.withButtons()
			if prompt.Kind != "button" || len(prompt.Buttons) != 2 || prompt.Buttons[0].Title != "Allow" || prompt.Buttons[1].Title != "Deny" {
				t.Fatalf("the prompt: %+v", prompt)
			}
			if !strings.Contains(prompt.Text, "write_file") {
				t.Errorf("the prompt does not say what it asks: %q", prompt.Text)
			}
			press := prompt.Buttons[1].ID
			if tc.allow {
				press = prompt.Buttons[0].ID
			}
			if rec := rig.deliver(phoneID, replyMsg(alice, press)); rec.Code != 200 {
				t.Fatal(rec.Code)
			}
			// The verdict is a message of its own: the prompt cannot be rewritten.
			rig.f.waitFor("the verdict", func() bool { return rig.f.saw(tc.verdict) })
			rig.f.waitFor("the final reply", func() bool { return rig.f.saw("finished") })
			if _, err := os.Stat(target); (err == nil) != tc.allow {
				t.Errorf("file written = %v, want %v", err == nil, tc.allow)
			}
		})
	}
}

func TestAStrangerCannotPressAnApproval(t *testing.T) {
	long := strings.Repeat("x", 3000)
	args, _ := json.Marshal(map[string]string{"path": filepath.Join(t.TempDir(), "x"), "content": long})
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "write_file", Arguments: string(args)}}}}}
	rig := newRig(t, echoAgent(p, new(atomic.Int32)))
	rig.say(alice, "write")
	prompt := rig.f.withButtons()
	if n := len([]rune(prompt.Text)); n > bodyLimit {
		t.Errorf("a button message of %d characters is more than WhatsApp takes", n)
	}
	// The engine sends the whole request before a prompt that shows only its start.
	whole := false
	for _, m := range rig.f.messages() {
		if len(m.Buttons) == 0 && strings.HasPrefix(m.Text, "The whole of what you are about to be asked") && strings.Count(m.Text, "x") >= 3000 {
			whole = true
		}
	}
	if !whole {
		t.Errorf("the whole request was not sent before the prompt: %d messages", len(rig.f.messages()))
	}
	rig.deliver(phoneID, replyMsg(stranger, prompt.Buttons[0].ID))
	time.Sleep(150 * time.Millisecond)
	if rig.f.saw("Allowed.") || rig.f.saw(chat.MsgNotAllowed) {
		t.Errorf("a stranger's press was answered or counted: %q", rig.f.texts())
	}
}

func TestATextTooLongForButtonsGoesBeforeThem(t *testing.T) {
	rig := newRig(t, echoAgent(&scripted{}, new(atomic.Int32)))
	tr := &transport{api: rig.g.API}
	long := "Allow this?\n" + strings.Repeat("y", 2000)
	if _, err := tr.SendApproval(context.Background(), alice, long, "tok", true); err != nil {
		t.Fatal(err)
	}
	m := rig.f.messages()
	if len(m) != 2 || m[0].Type != "text" || !strings.Contains(m[0].Text, "yyyy") || m[1].Text != allowQuestion || len(m[1].Buttons) != 3 {
		t.Fatalf("%+v", m)
	}
	if m[1].Buttons[1].Title != "Always" {
		t.Errorf("buttons: %+v", m[1].Buttons)
	}
}

func TestAnUnansweredPromptSaysItTimedOut(t *testing.T) {
	args, _ := json.Marshal(map[string]string{"path": filepath.Join(t.TempDir(), "x"), "content": "hi"})
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "1", Name: "write_file", Arguments: string(args)}}}}}
	rig := newRig(t, echoAgent(p, new(atomic.Int32)), func(g *Gateway) { g.ApprovalTimeout = 100 * time.Millisecond })
	rig.say(alice, "write")
	rig.f.withButtons()
	// WhatsApp cannot rewrite the prompt, so the closing line comes as a message, without the prompt repeated.
	rig.f.waitFor("the timeout notice", func() bool {
		for _, s := range rig.f.texts() {
			if s == "Timed out, denied." {
				return true
			}
		}
		return false
	})
}

func TestChoicesAreButtonsOrAList(t *testing.T) {
	panel := func(labels ...string) string {
		s := "question bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb:\nWhich? (pick one, " + fmt.Sprint(len(labels)) + " options — reply with the number or name):\n"
		for i, l := range labels {
			s += fmt.Sprintf("%d. %s\n", i+1, l)
		}
		return strings.TrimRight(s, "\n")
	}
	for name, tc := range map[string]struct {
		labels []string
		kind   string
	}{
		"three buttons": {[]string{"Morning", "Noon", "Evening"}, "button"},
		"a list":        {[]string{"A", "B", "C", "D", "E"}, "list"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: panel(tc.labels...)}, {Role: provider.RoleAssistant, Content: "got it"}}}
			rig := newRig(t, echoAgent(p, new(atomic.Int32)))
			rig.say(alice, "when?")
			m := rig.f.withButtons()
			if m.Kind != tc.kind || len(m.Buttons) != len(tc.labels) || m.Buttons[1].ID != chat.ChoiceData("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 1) {
				t.Fatalf("%+v", m)
			}
			rig.deliver(phoneID, replyMsg(alice, m.Buttons[1].ID))
			rig.f.waitFor("the answer to the pick", func() bool { return rig.f.saw("got it") })
		})
	}
	// Too many for a list is plain text.
	var many []string
	for i := range 11 {
		many = append(many, fmt.Sprint("opt", i))
	}
	p := &scripted{replies: []provider.Message{{Role: provider.RoleAssistant, Content: panel(many...)}}}
	rig := newRig(t, echoAgent(p, new(atomic.Int32)))
	rig.say(alice, "which?")
	rig.f.waitFor("the text", func() bool { return rig.f.saw("opt10") })
	for _, m := range rig.f.messages() {
		if len(m.Buttons) > 0 {
			t.Errorf("eleven options got a menu: %+v", m)
		}
	}
}

func TestSendFileUploadsThenAttaches(t *testing.T) {
	rig := newRig(t, echoAgent(&scripted{}, new(atomic.Int32)))
	if err := rig.g.SendFile(context.Background(), alice, "report.pdf", []byte("%PDF-the report")); err != nil {
		t.Fatal(err)
	}
	rig.f.mu.Lock()
	media, mimes := rig.f.media, rig.f.mediaMIM
	rig.f.mu.Unlock()
	if len(media) != 1 || media[0] != "%PDF-the report" || mimes[0] != "application/pdf" {
		t.Errorf("uploaded %q %q", media, mimes)
	}
	if m := rig.f.messages(); len(m) != 1 || m[0].Type != "document" || m[0].File != "report.pdf" || m[0].To != fmt.Sprint(alice) {
		t.Errorf("sent %+v", m)
	}
	if err := rig.g.API.SendDocument(context.Background(), "1", "big.bin", make([]byte, maxDocument+1)); err == nil {
		t.Error("a file over the limit was sent")
	}
}

func TestMetaSayingNoIsExplained(t *testing.T) {
	rig := newRig(t, echoAgent(&scripted{}, new(atomic.Int32)))
	rig.f.mu.Lock()
	rig.f.failWith = `{"error":{"message":"Re-engagement message","code":131047,"error_data":{"details":"More than 24 hours have passed since the recipient last replied to the sender number."}}}`
	rig.f.mu.Unlock()
	_, err := rig.g.API.SendText(context.Background(), "1", "late")
	ae, ok := err.(*APIError)
	if !ok || ae.Code != reengagement || ae.Fatal() || !strings.Contains(err.Error(), "within 24 hours") || !strings.Contains(err.Error(), "More than 24 hours") {
		t.Errorf("the 24-hour window: %v", err)
	}
	bad := NewAPI("wrong", phoneID)
	bad.Base = rig.f.srv.URL
	_, _, err = bad.Me(context.Background())
	if ae, ok := err.(*APIError); !ok || !ae.Fatal() || !strings.Contains(err.Error(), "token was refused") {
		t.Errorf("a refused token: %v", err)
	}
	name, num, err := rig.g.API.Me(context.Background())
	if err != nil || name != "Talaria Bot" || num != "+1 555 000 1111" {
		t.Errorf("Me: %q %q %v", name, num, err)
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[string]string{
		"**bold** and __also__":            "*bold* and *also*",
		"# A heading":                      "*A heading*",
		"see [the docs](https://x.io/a)":   "see the docs (https://x.io/a)",
		"use `**x**` here **now**":         "use `**x**` here *now*",
		"```\n**not bold**\n```\n**bold**": "```\n**not bold**\n```\n*bold*",
		"- a list\n- stays":                "- a list\n- stays",
		"an unclosed `tick **b**":          "an unclosed `tick *b*",
	} {
		if got := Format(in); got != want {
			t.Errorf("Format(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}
