package web

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/config"
	"talaria/internal/mailbox"
	"talaria/internal/memory"
)

type styleView struct {
	Style struct {
		Text    string `json:"text"`
		At      string `json:"at"`
		From    int    `json:"from"`
		Allowed bool   `json:"allowed"`
		Can     bool   `json:"can"`
	} `json:"style"`
}

func TestTheWritingStyleCanBeWrittenForgottenAndLearnedFromSettings(t *testing.T) {
	r := newRig(t)
	r.srv.Notes = &memory.Notes{Dir: t.TempDir(), Log: memory.OpenLog(filepath.Join(t.TempDir(), "c.jsonl"))}
	r.srv.Cfg = &config.Config{}
	r.srv.ConfigPath = filepath.Join(t.TempDir(), "config.json")
	r.srv.Mailbox = &mailbox.Service{}
	learned := 0
	r.srv.Sources.LearnStyle = func(context.Context) (string, int, error) {
		learned++
		return "writes casually and brief", 20, r.srv.Notes.SetLearnedStyle("writes casually and brief", 20)
	}
	r.login()
	var v styleView

	// Nothing is read until the owner allows it, and learning is only by their asking.
	_, body := r.do("GET", "/api/profile", nil)
	decode(t, body, &v)
	if v.Style.Allowed || !v.Style.Can || v.Style.Text != "" || learned != 0 {
		t.Fatalf("%+v learned=%d", v.Style, learned)
	}

	// Their own words.
	_, body = r.do("POST", "/api/profile", map[string]any{"style": "Short. Warm. Sign off with Cheers."})
	decode(t, body, &v)
	if v.Style.Text != "Short. Warm. Sign off with Cheers." || v.Style.From != 0 || v.Style.At == "" {
		t.Fatalf("%+v", v.Style)
	}
	if !strings.Contains(r.srv.Notes.Prompt(), "Sign off with Cheers") {
		t.Fatal("the style is not in the prompt")
	}
	// A learning pass does not replace what they wrote, and says why.
	if resp, body := r.do("POST", "/api/profile", map[string]any{"learn_now": true}); resp.StatusCode != 400 || !strings.Contains(string(body), "written by you") {
		// the stub above writes through SetLearnedStyle, which refuses
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if got := r.srv.Notes.Profile().Style; got != "Short. Warm. Sign off with Cheers." {
		t.Fatalf("their words were replaced: %q", got)
	}
	if resp, _ := r.do("POST", "/api/profile", map[string]any{"style": strings.Repeat("long ", 200)}); resp.StatusCode != 400 {
		t.Fatalf("a style over the limit answered %d", resp.StatusCode)
	}

	// Forget it, then learn: it is kept with where it came from.
	_, body = r.do("POST", "/api/profile", map[string]any{"style": ""})
	decode(t, body, &v)
	if v.Style.Text != "" {
		t.Fatalf("%+v", v.Style)
	}
	if resp, body := r.do("POST", "/api/profile", map[string]any{"learn_now": true}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	_, body = r.do("GET", "/api/profile", nil)
	decode(t, body, &v)
	if v.Style.Text != "writes casually and brief" || v.Style.From != 20 {
		t.Fatalf("%+v", v.Style)
	}

	// Saving the name leaves it alone.
	r.do("POST", "/api/profile", map[string]any{"profile": map[string]string{"name": "Ayo"}})
	if r.srv.Notes.Profile().Style == "" {
		t.Fatal("saving the profile forgot the style")
	}

	// Allowing it is kept in the settings file.
	_, body = r.do("POST", "/api/profile", map[string]any{"learn_style": true})
	decode(t, body, &v)
	saved, err := config.Load(r.srv.ConfigPath)
	if err != nil || !v.Style.Allowed || !saved.Email.LearnStyle {
		t.Fatalf("allowed=%v saved=%v err=%v", v.Style.Allowed, saved.Email.LearnStyle, err)
	}
	r.do("POST", "/api/profile", map[string]any{"learn_style": false})
	if saved, _ := config.Load(r.srv.ConfigPath); saved.Email.LearnStyle {
		t.Fatal("turning it off was not kept")
	}
}

func TestLearningTheStyleFromSettingsSaysWhyItFailed(t *testing.T) {
	r := newRig(t)
	r.srv.Notes = &memory.Notes{Dir: t.TempDir()}
	r.srv.Cfg = &config.Config{}
	r.login()
	if resp, _ := r.do("POST", "/api/profile", map[string]any{"learn_now": true}); resp.StatusCode != 501 {
		t.Fatalf("with no mailbox it answered %d", resp.StatusCode)
	}
	r.srv.Mailbox = &mailbox.Service{}
	r.srv.Sources.LearnStyle = func(context.Context) (string, int, error) {
		return "", 3, errors.New("only 3 of the sent messages had enough of your own writing in them to learn from")
	}
	resp, body := r.do("POST", "/api/profile", map[string]any{"learn_now": true})
	if resp.StatusCode != 502 || !strings.Contains(string(body), "only 3") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}
