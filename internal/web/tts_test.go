package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"talaria/internal/config"
)

// A fake OpenAI-style /audio/speech that remembers what it was asked to say.
type fakeTTS struct {
	srv   *httptest.Server
	calls atomic.Int32
	said  atomic.Value
	auth  atomic.Value
}

func newFakeTTS(t *testing.T) *fakeTTS {
	f := &fakeTTS{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.auth.Store(r.Header.Get("Authorization"))
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		f.said.Store(in["input"])
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("ID3audio"))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func speakRig(t *testing.T, f *fakeTTS) *rig {
	t.Helper()
	r := newRig(t)
	r.srv.Cfg = &config.Config{}
	if f != nil {
		r.srv.Cfg.Synthesis = config.Synthesis{BaseURL: f.srv.URL + "/v1", Model: "tts-1", Voice: "nova", APIKey: "sk-secret-key"}
	}
	r.srv.ConfigPath = filepath.Join(t.TempDir(), "config.json")
	r.srv.Getenv = func(string) string { return "" }
	r.login()
	return r
}

func TestAReplyIsReadAloudAPieceAtATimeAndNothingIsKept(t *testing.T) {
	f := newFakeTTS(t)
	r := speakRig(t, f)
	reply := "## Plan\n\nHere is **the** plan, see [the docs](https://example.com). " + strings.Repeat("Another sentence goes here to make this longer. ", 30)
	resp, body := r.do("POST", "/api/speak/say", map[string]any{"text": reply, "part": 0})
	if resp.StatusCode != 200 || string(body) != "ID3audio" || resp.Header.Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	said, _ := f.said.Load().(string)
	if strings.ContainsAny(said, "#*[]") || strings.Contains(said, "https://") || !strings.Contains(said, "the docs") {
		t.Fatalf("the service was sent markup: %q", said)
	}
	if f.auth.Load() != "Bearer sk-secret-key" {
		t.Fatalf("auth %v", f.auth.Load())
	}
	n := resp.Header.Get("X-Parts")
	if n == "" || n == "0" || n == "1" {
		t.Fatalf("a long reply should be several pieces: %q", n)
	}
	// Asking for a later piece gives different words; one past the end is refused.
	r.do("POST", "/api/speak/say", map[string]any{"text": reply, "part": 1})
	if second, _ := f.said.Load().(string); second == said {
		t.Fatal("the second piece said the same as the first")
	}
	if resp, _ := r.do("POST", "/api/speak/say", map[string]any{"text": reply, "part": 99}); resp.StatusCode != 400 {
		t.Fatalf("a piece that does not exist: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/api/speak/say", map[string]any{"text": "  ", "part": 0}); resp.StatusCode != 400 {
		t.Fatalf("nothing to say: %d", resp.StatusCode)
	}
}

func TestReadingAloudNeedsASignedInPageAndAService(t *testing.T) {
	r := speakRig(t, nil)
	if resp, _ := r.do("POST", "/api/speak/say", map[string]any{"text": "hello", "part": 0}); resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("no service: %d", resp.StatusCode)
	}
	f := newFakeTTS(t)
	r2 := newRig(t)
	r2.srv.Cfg = &config.Config{Synthesis: config.Synthesis{BaseURL: f.srv.URL + "/v1", APIKey: "k"}}
	if resp, _ := r2.do("POST", "/api/speak/say", map[string]any{"text": "hello", "part": 0}); resp.StatusCode != 401 {
		t.Fatalf("signed out: %d", resp.StatusCode)
	}
	if f.calls.Load() != 0 {
		t.Fatal("a signed-out request reached the speech service")
	}
}

func TestTheSpeechSettingsSaveHideTheKeyAndRefuseAnOpenAddress(t *testing.T) {
	f := newFakeTTS(t)
	r := speakRig(t, nil)
	save := map[string]any{"base_url": f.srv.URL + "/v1", "model": "tts-1", "voice": "alloy", "api_key": "sk-tts-key"}
	resp, body := r.do("POST", "/api/speak", save)
	var v speakView
	if err := json.Unmarshal(body, &v); err != nil || resp.StatusCode != 200 || !v.Available || !v.HasKey || v.KeySource != "settings" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "sk-tts-key") {
		t.Fatal("the key came back out")
	}
	// A blank key keeps the saved one.
	save["api_key"] = ""
	save["voice"] = "nova"
	r.do("POST", "/api/speak", save)
	if r.srv.Cfg.Synthesis.APIKey != "sk-tts-key" || r.srv.Cfg.Synthesis.Voice != "nova" {
		t.Fatalf("%+v", r.srv.Cfg.Synthesis)
	}
	// Your replies and the key do not cross the internet in the clear.
	if resp, _ := r.do("POST", "/api/speak", map[string]any{"base_url": "http://tts.example.com/v1"}); resp.StatusCode != 400 {
		t.Fatalf("a plain http address on the internet: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/api/speak", map[string]any{"base_url": "ftp://x"}); resp.StatusCode != 400 {
		t.Fatalf("not http: %d", resp.StatusCode)
	}
	// The test button says a few words.
	resp, body = r.do("POST", "/api/speak/test", map[string]any{})
	if !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	// Turning it off clears everything.
	r.do("POST", "/api/speak", map[string]any{"disconnect": true})
	if r.srv.Cfg.Synthesis.Configured() {
		t.Fatalf("%+v", r.srv.Cfg.Synthesis)
	}
}

func TestADefaultKeyIsNotSentToAnotherAddress(t *testing.T) {
	// With a custom address and no key named, the usual OPENAI_API_KEY must not be sent along.
	syn := config.Synthesis{BaseURL: "https://tts.example.org/v1"}
	if _, ok := syn.Speaker(func(string) string { return "sk-openai" }); ok {
		t.Fatal("OPENAI_API_KEY was taken for another service")
	}
	// A server on this machine needs no key at all.
	if _, ok := (config.Synthesis{BaseURL: "http://localhost:8880/v1"}).Speaker(func(string) string { return "" }); !ok {
		t.Fatal("a local server was refused for having no key")
	}
	// The usual service still finds its usual key.
	sp, ok := (config.Synthesis{BaseURL: "https://api.openai.com/v1"}).Speaker(func(k string) string {
		if k == "OPENAI_API_KEY" {
			return "sk-openai"
		}
		return ""
	})
	if !ok || sp.Key != "sk-openai" {
		t.Fatalf("%v %v", sp, ok)
	}
	_ = io.Discard
}
