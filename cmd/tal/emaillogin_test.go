package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"talaria/internal/config"
	"talaria/internal/mailbox"
	"talaria/internal/oauth"
	"talaria/internal/vault"
)

// fakeProvider plays Google or Microsoft: an authorization page that sends the browser straight back with a code, a
// token endpoint that checks the PKCE proof, the client and the grant, and a revocation endpoint.
type fakeProvider struct {
	srv *httptest.Server

	mu         sync.Mutex
	authQuery  url.Values
	tokenForms []url.Values
	revoked    []string
	challenge  string
	secret     string // the client secret the token endpoint demands, if any
	rotate     bool   // hand out a new refresh token each time, as Microsoft does
	refreshes  int
}

func newFakeProvider(t *testing.T) *fakeProvider {
	f := &fakeProvider{}
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.authQuery, f.challenge = q, q.Get("code_challenge")
		f.mu.Unlock()
		back, _ := url.Parse(q.Get("redirect_uri"))
		v := back.Query()
		v.Set("code", "the-code")
		v.Set("state", q.Get("state"))
		back.RawQuery = v.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.tokenForms = append(f.tokenForms, r.PostForm)
		deny := func(code string) {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"` + code + `"}`))
		}
		if r.PostForm.Get("client_id") != "client-1" || (f.secret != "" && r.PostForm.Get("client_secret") != f.secret) {
			deny("invalid_client")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if r.PostForm.Get("code") != "the-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
				deny("invalid_grant")
				return
			}
			w.Write([]byte(`{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600,"token_type":"Bearer","scope":"granted"}`))
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "refresh-1" && r.PostForm.Get("refresh_token") != "refresh-2" {
				deny("invalid_grant")
				return
			}
			f.refreshes++
			if f.rotate {
				w.Write([]byte(`{"access_token":"access-2","refresh_token":"refresh-2","expires_in":3600,"token_type":"Bearer"}`))
				return
			}
			w.Write([]byte(`{"access_token":"access-2","expires_in":3600,"token_type":"Bearer"}`))
		default:
			deny("unsupported_grant_type")
		}
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		f.mu.Unlock()
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// point makes the mail provider talk to this fake, and its mail server to a closed port unless a test gives one.
func (f *fakeProvider) point(t *testing.T) {
	mailProviderHook = func(p *mailbox.OAuthProvider) {
		p.AuthURL, p.TokenURL, p.RevokeURL = f.srv.URL+"/authorize", f.srv.URL+"/token", f.srv.URL+"/revoke"
		p.IMAP, p.SMTP = "127.0.0.1:1", "127.0.0.1:1"
	}
	t.Cleanup(func() { mailProviderHook = nil })
}

func googleCfg() (*config.Config, map[string]string) {
	return &config.Config{Email: config.Email{Auth: "google", Address: "me@gmail.com", ClientID: "client-1"}},
		map[string]string{"TALARIA_EMAIL_CLIENT_SECRET": "client-secret"}
}

func mailLogin(t *testing.T, cfg *config.Config, home string, env map[string]string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runEmailLogin(context.Background(), cfg, envOf(env), home, args, nil, &out, fakeDeps(env))
	return out.String(), err
}

func TestEmailLoginSignsInAndKeepsTheTokensInTheVault(t *testing.T) {
	f := newFakeProvider(t)
	f.secret = "client-secret"
	f.point(t)
	cfg, env := googleCfg()
	home := t.TempDir()
	vault.ForTests(t)
	setUpVault(t, cfg, home)

	out, err := mailLogin(t, cfg, home, env, "login")
	if err != nil || !strings.Contains(out, "signed in to Google for me@gmail.com") {
		t.Fatalf("%v\n%s", err, out)
	}
	// The mail server in this test is a closed port: that is said, but it does not undo the sign-in.
	if !strings.Contains(out, "reading the mailbox with it failed") {
		t.Errorf("proof not attempted:\n%s", out)
	}
	for _, secret := range []string{"access-1", "refresh-1", "client-secret"} {
		if strings.Contains(out, secret) {
			t.Errorf("%s was printed", secret)
		}
	}

	f.mu.Lock()
	q, forms := f.authQuery, f.tokenForms
	f.mu.Unlock()
	if q.Get("client_id") != "client-1" || q.Get("code_challenge_method") != "S256" || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" ||
		!strings.Contains(q.Get("scope"), "mail.google.com") || q.Get("resource") != "" {
		t.Errorf("the sign-in request: %v", q)
	}
	if !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Errorf("Google gets the loopback address: %s", q.Get("redirect_uri"))
	}
	if len(forms) != 1 || forms[0].Get("client_secret") != "client-secret" || forms[0].Get("resource") != "" {
		t.Errorf("the code was exchanged with %v", forms)
	}

	v, err := openVault(cfg, home, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := v.Get(mailCred)
	if !ok || c.OAuth == nil || c.OAuth.RefreshToken != "refresh-1" || c.OAuth.AccessToken != "access-1" || c.OAuth.ClientSecret != "client-secret" || c.OAuth.Resource != "" {
		t.Fatalf("kept: %+v", c.OAuth)
	}
	if _, clash := v.Get(oauth.CredentialName("email")); clash {
		t.Error("the sign-in took an MCP server's name")
	}

	// Signing out tells Google to forget it and removes it from the vault.
	out, err = mailLogin(t, cfg, home, env, "logout")
	if err != nil || !strings.Contains(out, "told to forget") {
		t.Fatalf("%v\n%s", err, out)
	}
	f.mu.Lock()
	revoked := f.revoked
	f.mu.Unlock()
	if len(revoked) != 1 || revoked[0] != "refresh-1" {
		t.Errorf("revoked %v", revoked)
	}
	if v, _ = openVault(cfg, home, nil, nil); v != nil {
		if _, still := v.Get(mailCred); still {
			t.Error("still in the vault")
		}
	}
	if _, err := mailLogin(t, cfg, home, env, "logout"); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Errorf("%v", err)
	}
}

func TestMicrosoftIsSentBackToLocalhostAndNeedsNoSecret(t *testing.T) {
	f := newFakeProvider(t)
	f.point(t)
	cfg := &config.Config{Email: config.Email{Auth: "microsoft", Address: "me@outlook.com", ClientID: "client-1", Tenant: "contoso.com"}}
	home := t.TempDir()
	vault.ForTests(t)
	setUpVault(t, cfg, home)
	mailProviderHook = func(p *mailbox.OAuthProvider) { // keep the real shape, move only the servers
		if !strings.Contains(p.AuthURL, "/contoso.com/oauth2/v2.0/authorize") || p.RedirectHost != "localhost" || !strings.Contains(p.Scope, "offline_access") {
			t.Errorf("the provider: %+v", p)
		}
		p.AuthURL, p.TokenURL, p.RevokeURL, p.IMAP, p.SMTP = f.srv.URL+"/authorize", f.srv.URL+"/token", "", "127.0.0.1:1", "127.0.0.1:1"
	}
	out, err := mailLogin(t, cfg, home, nil, "login")
	if err != nil || !strings.Contains(out, "signed in to Microsoft") {
		t.Fatalf("%v\n%s", err, out)
	}
	f.mu.Lock()
	redirect := f.authQuery.Get("redirect_uri")
	f.mu.Unlock()
	if !strings.HasPrefix(redirect, "http://localhost:") {
		t.Errorf("Microsoft gets localhost: %s", redirect)
	}
	// No revocation endpoint: signing out still works, and says so.
	out, err = mailLogin(t, cfg, home, nil, "logout")
	if err != nil || !strings.Contains(out, "was not told") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestEmailLoginSaysWhatIsMissing(t *testing.T) {
	cases := map[string]struct {
		cfg  *config.Config
		env  map[string]string
		want string
	}{
		"no OAuth":      {&config.Config{Email: config.Email{Address: "me@gmail.com", Password: "pw"}}, nil, "does not sign in with OAuth"},
		"nothing":       {&config.Config{}, nil, "does not sign in with OAuth"},
		"no client":     {&config.Config{Email: config.Email{Auth: "microsoft", Address: "me@outlook.com"}}, nil, "client ID is needed"},
		"no secret":     {&config.Config{Email: config.Email{Auth: "google", Address: "me@gmail.com", ClientID: "c"}}, nil, "has a secret"},
		"bad provider":  {&config.Config{Email: config.Email{Auth: "yahoo", Address: "me@yahoo.com"}}, nil, `"google" or "microsoft"`},
		"no address":    {&config.Config{Email: config.Email{Auth: "microsoft", ClientID: "c"}}, nil, "no address is set"},
		"bad tenant":    {&config.Config{Email: config.Email{Auth: "microsoft", ClientID: "c", Address: "me@outlook.com", Tenant: "a/b"}}, nil, "tenant"},
		"from the env":  {&config.Config{}, map[string]string{"TALARIA_EMAIL_AUTH": "microsoft", "TALARIA_EMAIL": "me@outlook.com"}, "client ID is needed"},
		"unknown usage": {&config.Config{Email: config.Email{Auth: "google"}}, nil, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "unknown usage" {
				if _, err := mailLogin(t, tc.cfg, t.TempDir(), tc.env, "login", "extra"); err == nil || !strings.Contains(err.Error(), "usage: tal email") {
					t.Errorf("%v", err)
				}
				return
			}
			_, err := mailLogin(t, tc.cfg, t.TempDir(), tc.env, "login")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%v", err)
			}
		})
	}
	// With everything set but no vault, it says to make one rather than doing a sign-in it cannot keep.
	cfg, env := googleCfg()
	vault.ForTests(t)
	t.Setenv("TALARIA_VAULT_PASSPHRASE", "")
	if _, err := mailLogin(t, cfg, t.TempDir(), env, "login"); err == nil || !strings.Contains(err.Error(), "tal vault init") {
		t.Errorf("%v", err)
	}
}

func TestTheMailboxReadsWithARenewedToken(t *testing.T) {
	f := newFakeProvider(t)
	f.rotate = true
	f.point(t)
	cfg, env := googleCfg()
	home := t.TempDir()
	vault.ForTests(t)
	setUpVault(t, cfg, home)

	// A sign-in whose access token has run out: reading renews it, and the server only takes the renewed one.
	v, err := openVault(cfg, home, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := &vault.OAuthData{TokenEndpoint: f.srv.URL + "/token", ClientID: "client-1", ClientSecret: "client-secret",
		AccessToken: "access-0", RefreshToken: "refresh-1", Expiry: time.Now().Add(-time.Hour)}
	if err := oauth.SaveProvider(v, mailCred, f.srv.URL+"/token", old); err != nil {
		t.Fatal(err)
	}
	srv, adjust := startTinyIMAP(t)
	srv.token = "access-2"

	var out bytes.Buffer
	if err := runEmailVault(context.Background(), cfg, envOf(env), v, []string{"folders"}, &out, adjust); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "INBOX") {
		t.Errorf("%s", out.String())
	}
	f.mu.Lock()
	refreshes, forms := f.refreshes, f.tokenForms
	f.mu.Unlock()
	if refreshes != 1 || forms[0].Get("resource") != "" || forms[0].Get("client_secret") != "client-secret" {
		t.Errorf("renewed %d times with %v", refreshes, forms)
	}
	c, _ := v.Get(mailCred)
	if c.OAuth.AccessToken != "access-2" || c.OAuth.RefreshToken != "refresh-2" {
		t.Errorf("the renewed tokens were not kept: %+v", c.OAuth)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, line := range srv.cmds {
		if strings.Contains(line, " LOGIN") {
			t.Errorf("a password sign-in was tried: %s", line)
		}
		if strings.Contains(line, "access-2") {
			t.Errorf("the token went over the wire unencoded: %s", line)
		}
	}

	// Not signed in at all: the error says how.
	cfg2, env2 := googleCfg()
	home2 := t.TempDir()
	setUpVault(t, cfg2, home2)
	v2, _ := openVault(cfg2, home2, nil, nil)
	out.Reset()
	err = runEmailVault(context.Background(), cfg2, envOf(env2), v2, []string{"folders"}, &out, adjust)
	if err == nil || !strings.Contains(err.Error(), "tal email login") {
		t.Errorf("%v", err)
	}
	// No vault: the mailbox exists and says what is needed when it is used.
	err = runEmailVault(context.Background(), cfg2, envOf(env2), nil, []string{"folders"}, &out, adjust)
	if err == nil || !strings.Contains(err.Error(), "tal vault init") {
		t.Errorf("%v", err)
	}
}

func TestMailOAuthSettingsAreKeptFromShellsAndScrubbedFromOutput(t *testing.T) {
	cfg, env := googleCfg()
	cfg.Email.ClientSecretEnv = "MY_CLIENT_SECRET"
	f := buildFence(cfg, "/h/config.json", "/h")
	deny := map[string]bool{}
	for _, n := range f.EnvDeny {
		deny[n] = true
	}
	for _, n := range mailEnvDeny() {
		if !deny[n] {
			t.Errorf("%s reaches the agent's shell", n)
		}
	}
	found := false
	for _, s := range collectSecrets(cfg, envOf(env), nil) {
		found = found || s == "client-secret"
	}
	if !found {
		t.Error("the client secret is not scrubbed from output")
	}
}

func TestDoctorSaysWhetherTheMailboxIsSignedIn(t *testing.T) {
	cfg, env := googleCfg()
	home := t.TempDir()
	vault.ForTests(t)
	setUpVault(t, cfg, home)
	m, problems, configured := mailConfigFor(cfg, envOf(env))
	if !configured || len(problems) != 0 || m.OAuth == nil || m.Server != "imap.gmail.com:993" || m.SMTP != "smtp.gmail.com:465" || m.Password != "" {
		t.Fatalf("%+v %v", m, problems)
	}
	run := func() string {
		var out bytes.Buffer
		ok := func(f string, a ...any) { out.WriteString("ok " + fmt.Sprintf(f, a...) + "\n") }
		note := func(f string, a ...any) { out.WriteString("note " + fmt.Sprintf(f, a...) + "\n") }
		bad := func(f string, a ...any) { out.WriteString("FIX " + fmt.Sprintf(f, a...) + "\n") }
		mailSignInStatus(cfg, home, m, ok, note, bad)
		return out.String()
	}
	if out := run(); !strings.Contains(out, "FIX not signed in: run `tal email login`") || !strings.Contains(out, "signs in with Google") {
		t.Errorf("%s", out)
	}
	v, _ := openVault(cfg, home, nil, nil)
	oauth.SaveProvider(v, mailCred, "https://oauth2.googleapis.com/token", &vault.OAuthData{TokenEndpoint: "https://oauth2.googleapis.com/token", ClientID: "c", AccessToken: "a", RefreshToken: "r"})
	if out := run(); !strings.Contains(out, "ok signed in") {
		t.Errorf("%s", out)
	}
	// A Microsoft mailbox on an app password is pointed at the OAuth option; so is a Gmail one.
	prov := `{"profiles":{"m":{"base_url":"http://localhost:1/v1"}}}`
	out, _ := doctorOn(t, prov, map[string]string{"TALARIA_EMAIL": "me@gmail.com", "TALARIA_EMAIL_PASSWORD": "pw"}, nil)
	if !strings.Contains(out, `set email.auth to "google"`) {
		t.Errorf("%s", out)
	}
}
