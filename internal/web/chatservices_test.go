package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"talaria/internal/config"
)

// A service that calls the web address itself (WhatsApp's webhook) is served with no web sign-in, and only at the
// exact path it was mounted on.
func TestAPublicHandlerIsServedWithoutASignIn(t *testing.T) {
	r := fallbackRig(t)
	var got string
	r.srv.Public = map[string]http.Handler{"/whatsapp/webhook": http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		got = req.Method + " " + string(b)
		w.Write([]byte("hello meta"))
	})}
	ts := httptest.NewServer(r.srv.Handler())
	t.Cleanup(ts.Close)

	resp, err := http.Post(ts.URL+"/whatsapp/webhook", "application/json", strings.NewReader(`{"a":1}`)) // no cookie, no X-Talaria header
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "hello meta" || got != `POST {"a":1}` {
		t.Errorf("%d %q %q", resp.StatusCode, b, got)
	}
	// The signed-in API is still closed to a caller with no session.
	resp, err = http.Get(ts.URL + "/api/settings")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Error("the settings were served without a sign-in")
	}
	// Nothing is mounted when nothing was given.
	r.srv.Public = nil
	ts2 := httptest.NewServer(r.srv.Handler())
	t.Cleanup(ts2.Close)
	resp, err = http.Post(ts2.URL+"/whatsapp/webhook", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Error("a webhook answered that was never mounted")
	}
}

func TestSettingsShowSlackAndWhatsAppWithoutTheirSecrets(t *testing.T) {
	r := fallbackRig(t)
	r.srv.Cfg.Slack.Token = "xoxb-secret-value"
	r.srv.Cfg.WhatsApp.Token = "wa-secret-value"
	_, b := r.do("GET", "/api/settings", nil)
	if strings.Contains(string(b), "secret-value") {
		t.Fatal("a token reached the settings page")
	}
	var v struct {
		Chats []struct {
			Service   string
			Connected bool
			Source    string
		}
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, c := range v.Chats {
		if c.Connected {
			seen[c.Service] = c.Source
		}
	}
	if seen["slack"] != "settings" || seen["whatsapp"] != "settings" {
		t.Errorf("%v", seen)
	}
	// Their several secrets are not set through the single-token form.
	for _, svc := range []string{"slack", "whatsapp"} {
		resp, body := r.do("POST", "/api/settings", map[string]any{"chat_token": map[string]any{"service": svc, "token": "x"}})
		if resp.StatusCode != 400 || !strings.Contains(string(body), "more than one secret") {
			t.Errorf("%s: %d %s", svc, resp.StatusCode, body)
		}
	}
	if r.srv.Cfg.Slack.Token != "xoxb-secret-value" {
		t.Error("the refused save changed the token")
	}
}

func TestSettingsShowAMailboxThatSignsInWithOAuth(t *testing.T) {
	r := fallbackRig(t)
	r.srv.Cfg.Email = config.Email{Auth: "google", Address: "me@gmail.com"}
	read := func() settingsEmail {
		_, b := r.do("GET", "/api/settings", nil)
		var v struct{ Email settingsEmail }
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v.Email
	}
	// Without a client ID it says what is missing, not "no app password".
	if e := read(); e.Auth != "google" || e.Available || !strings.Contains(e.Status, "client ID") || strings.Contains(e.Status, "password") {
		t.Errorf("%+v", e)
	}
	r.srv.Cfg.Email.ClientID = "id"
	if e := read(); e.Available || !strings.Contains(e.Status, "secret") {
		t.Errorf("%+v", e)
	}
	r.srv.Cfg.Email.ClientSecret = "s"
	e := read()
	if !e.Available || !e.Configured || e.HasPassword || !strings.Contains(e.Status, "tal email login") {
		t.Errorf("%+v", e)
	}
	_, b := r.do("GET", "/api/settings", nil)
	if strings.Contains(string(b), `"s"`) && strings.Contains(string(b), "client_secret") {
		t.Error("the client secret reached the settings page")
	}
	// Saving the address needs no password.
	if resp, body := r.do("POST", "/api/settings", map[string]any{"email": map[string]any{"address": "other@gmail.com"}}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if r.srv.Cfg.Email.Address != "other@gmail.com" || r.srv.Cfg.Email.Auth != "google" || r.srv.Cfg.Email.ClientID != "id" {
		t.Errorf("saved: %+v", r.srv.Cfg.Email)
	}
	// A provider that is not one is said so.
	r.srv.Cfg.Email.Auth = "yahoo"
	if e := read(); e.Available || !strings.Contains(e.Status, `"google" or "microsoft"`) {
		t.Errorf("%+v", e)
	}
}
