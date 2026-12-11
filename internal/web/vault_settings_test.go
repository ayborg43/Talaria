package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/config"
	"talaria/internal/vault"
)

// vaultTestServer wires a Server to a vault in a blank directory: the vault
// file is made by seeding, and the passphrase comes from the environment like
// it does where Talaria runs unattended.
func vaultTestServer(t *testing.T, passphrase string) (*Server, string) {
	t.Helper()
	vault.ForTests(t)
	dir := t.TempDir()
	s := &Server{
		Cfg:        &config.Config{},
		ConfigPath: filepath.Join(dir, "config.json"),
		Getenv: func(k string) string {
			if k == "TALARIA_VAULT_PASSPHRASE" {
				return passphrase
			}
			return ""
		},
	}
	return s, filepath.Join(dir, "vault.enc")
}

func seedVault(t *testing.T, path, passphrase string) {
	t.Helper()
	v, err := vault.Create(path, passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Add(vault.Credential{Name: "x", Kind: vault.KindLogin, Username: "me", Secret: "s3cret-pw", Sites: []string{"x.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := v.Add(vault.Credential{Name: "api", Kind: vault.KindSecret, Secret: "s3cret-key", Sites: []string{"api.example.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := v.Add(vault.Credential{Name: "mcp", Kind: vault.KindOAuth, Sites: []string{"mcp.example.com"},
		OAuth: &vault.OAuthData{TokenEndpoint: "https://mcp.example.com/token", ClientID: "c", AccessToken: "s3cret-tok"}}); err != nil {
		t.Fatal(err)
	}
}

func getVaultSettings(t *testing.T, s *Server) (int, settingsView, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.settingsGet(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var view settingsView
	if err := json.NewDecoder(rec.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	return rec.Code, view, rec.Body.String()
}

func postSettings(t *testing.T, s *Server, payload string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.settingsPost(rec, httptest.NewRequest(http.MethodPost, "/api/settings", strings.NewReader(payload)))
	return rec.Code, rec.Body.String()
}

func TestSettingsGetListsVaultWithoutSecrets(t *testing.T) {
	s, path := vaultTestServer(t, "right-horse-battery")
	seedVault(t, path, "right-horse-battery")
	code, view, body := getVaultSettings(t, s)
	if code != http.StatusOK {
		t.Fatalf("get settings: %d (%s)", code, body)
	}
	if view.VaultStatus != "" {
		t.Fatalf("vault status: %q", view.VaultStatus)
	}
	if len(view.Vault) != 2 {
		t.Fatalf("vault lists logins and secrets but not OAuth: %+v", view.Vault)
	}
	for _, c := range view.Vault {
		if c.Name == "x" && (c.Kind != vault.KindLogin || c.Username != "me" || len(c.Sites) != 1 || c.Sites[0] != "x.com") {
			t.Fatalf("login entry: %+v", c)
		}
		if c.Name == "api" && c.Kind != vault.KindSecret {
			t.Fatalf("secret entry: %+v", c)
		}
	}
	if strings.Contains(body, "s3cret") {
		t.Fatal("a secret reached the page")
	}
}

func TestSaveVaultCredentialAddAndDelete(t *testing.T) {
	s, path := vaultTestServer(t, "right-horse-battery")
	seedVault(t, path, "right-horse-battery")
	code, body := postSettings(t, s, `{"vault_credential":{"op":"add","name":"gh","username":"me","password":"pw123","sites":"github.com"}}`)
	if code != http.StatusOK {
		t.Fatalf("add: %d (%s)", code, body)
	}
	_, view, _ := getVaultSettings(t, s)
	found := false
	for _, c := range view.Vault {
		if c.Name == "gh" {
			found = c.Kind == vault.KindLogin && c.Username == "me"
		}
	}
	if !found {
		t.Fatalf("added login is not listed: %+v", view.Vault)
	}
	code, body = postSettings(t, s, `{"vault_credential":{"op":"delete","name":"gh"}}`)
	if code != http.StatusOK {
		t.Fatalf("delete: %d (%s)", code, body)
	}
	_, view, _ = getVaultSettings(t, s)
	for _, c := range view.Vault {
		if c.Name == "gh" {
			t.Fatalf("deleted login is still listed: %+v", view.Vault)
		}
	}
	code, body = postSettings(t, s, `{"vault_credential":{"op":"delete","name":"gh"}}`)
	if code != http.StatusBadRequest {
		t.Fatalf("deleting twice: %d (%s)", code, body)
	}
}

func TestSaveVaultCredentialValidation(t *testing.T) {
	s, path := vaultTestServer(t, "right-horse-battery")
	seedVault(t, path, "right-horse-battery")
	for _, payload := range []string{
		`{"vault_credential":{"op":"add","name":"gh","username":"me","password":"pw123"}}`,
		`{"vault_credential":{"op":"add","name":"gh","username":"me","password":"pw123","sites":"github.com/login"}}`,
		`{"vault_credential":{"op":"rename","name":"gh"}}`,
		`{"vault_credential":{"op":"delete"}}`,
	} {
		if code, body := postSettings(t, s, payload); code != http.StatusBadRequest {
			t.Fatalf("%s: %d (%s)", payload, code, body)
		}
	}
	// A name without a username saves a single key value, not a login.
	if code, body := postSettings(t, s, `{"vault_credential":{"op":"add","name":"api2","password":"pw123","sites":"github.com"}}`); code != http.StatusOK {
		t.Fatalf("add secret: %d (%s)", code, body)
	}
	_, view, _ := getVaultSettings(t, s)
	found := false
	for _, c := range view.Vault {
		if c.Name == "api2" {
			found = c.Kind == vault.KindSecret && c.Username == ""
		}
	}
	if !found {
		t.Fatalf("added secret is not listed: %+v", view.Vault)
	}
}

func TestVaultLockedStatus(t *testing.T) {
	_, path := vaultTestServer(t, "right-horse-battery")
	seedVault(t, path, "right-horse-battery")

	locked, _ := vaultTestServer(t, "wrong-passphrase-here")
	if code, view, _ := getVaultSettings(t, locked); code != http.StatusOK || len(view.Vault) != 0 || view.VaultStatus == "" {
		t.Fatalf("wrong passphrase: %d (%+v)", code, view)
	}
	if code, body := postSettings(t, locked, `{"vault_credential":{"op":"delete","name":"x"}}`); code != http.StatusBadRequest {
		t.Fatalf("saving while locked: %d (%s)", code, body)
	}

	missing, _ := vaultTestServer(t, "")
	if code, view, _ := getVaultSettings(t, missing); code != http.StatusOK || view.VaultStatus == "" {
		t.Fatalf("no passphrase: %d (%+v)", code, view)
	}

	fresh, _ := vaultTestServer(t, "right-horse-battery")
	_ = path
	if code, view, _ := getVaultSettings(t, fresh); code != http.StatusOK || !view.VaultNone {
		t.Fatalf("no vault file: %d (%+v)", code, view)
	}
	if code, body := postSettings(t, fresh, `{"vault_credential":{"op":"add","name":"gh","password":"pw","sites":"github.com"}}`); code != http.StatusBadRequest || !strings.Contains(body, "no vault") {
		t.Fatalf("saving with no vault: %d (%s)", code, body)
	}
}

// More logins than one per site: a second login on a site gets its own label, a label made from the site and the
// username when none is given, and a label already in use is refused instead of replacing that login. What is typed
// as a label is made into one the vault takes.
func TestManyLoginsKeepTheirOwnLabels(t *testing.T) {
	s, path := vaultTestServer(t, "right-horse-battery")
	seedVault(t, path, "right-horse-battery")
	names := map[string]string{}
	for _, payload := range []string{
		`{"vault_credential":{"op":"add","username":"ayo@work.com","password":"pw1","sites":"x.com"}}`,
		`{"vault_credential":{"op":"add","username":"ayo@home.com","password":"pw2","sites":"x.com"}}`,
		`{"vault_credential":{"op":"add","name":"Work LinkedIn","username":"ayo","password":"pw3","sites":"linkedin.com www.linkedin.com"}}`,
	} {
		code, body := postSettings(t, s, payload)
		if code != http.StatusOK {
			t.Fatalf("%s: %d (%s)", payload, code, body)
		}
		var d struct{ Name string }
		json.Unmarshal([]byte(body), &d)
		names[d.Name] = payload
	}
	for _, want := range []string{"x-ayo", "x-ayo-2", "work-linkedin"} {
		if names[want] == "" {
			t.Fatalf("labels %v, want %s", names, want)
		}
	}
	if code, body := postSettings(t, s, `{"vault_credential":{"op":"add","name":"x","username":"other","password":"pw","sites":"x.com"}}`); code != http.StatusConflict || !strings.Contains(body, "already saved") {
		t.Fatalf("a label in use: %d (%s)", code, body)
	}
	v, err := vault.Open(path, "right-horse-battery", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := v.Get("x"); c.Username != "me" || c.Secret != "s3cret-pw" {
		t.Fatalf("the first login was replaced: %+v", c)
	}
	if c, _ := v.Get("work-linkedin"); len(c.Sites) != 2 {
		t.Fatalf("sites: %v", c.Sites)
	}
}

// An edit changes a login's username and sites, and its password only when a new one is typed.
func TestEditingALoginKeepsItsPasswordUnlessANewOneIsGiven(t *testing.T) {
	s, path := vaultTestServer(t, "right-horse-battery")
	seedVault(t, path, "right-horse-battery")
	if code, body := postSettings(t, s, `{"vault_credential":{"op":"edit","name":"x","username":"me2","sites":"x.com, twitter.com"}}`); code != http.StatusOK {
		t.Fatalf("edit: %d (%s)", code, body)
	}
	v, _ := vault.Open(path, "right-horse-battery", nil)
	if c, _ := v.Get("x"); c.Username != "me2" || c.Secret != "s3cret-pw" || len(c.Sites) != 2 {
		t.Fatalf("after edit: %+v", c)
	}
	if code, body := postSettings(t, s, `{"vault_credential":{"op":"edit","name":"x","password":"new-pw","sites":"x.com"}}`); code != http.StatusOK {
		t.Fatalf("edit: %d (%s)", code, body)
	}
	v, _ = vault.Open(path, "right-horse-battery", nil)
	if c, _ := v.Get("x"); c.Secret != "new-pw" || c.Username != "me2" {
		t.Fatalf("after a new password: %+v", c)
	}
	for _, payload := range []string{
		`{"vault_credential":{"op":"edit","name":"ghost","sites":"x.com"}}`,
		`{"vault_credential":{"op":"edit","name":"x","sites":""}}`,
		`{"vault_credential":{"op":"edit","name":"mcp","sites":"mcp.example.com"}}`,
	} {
		if code, body := postSettings(t, s, payload); code != http.StatusBadRequest {
			t.Fatalf("%s: %d (%s)", payload, code, body)
		}
	}
}

// With no vault, Settings says so and can make one: a key file only Talaria's user can read is written beside the
// config, and the config names it, so the vault opens again after a restart. A second make is refused.
func TestSettingsCanMakeTheVault(t *testing.T) {
	s, path := vaultTestServer(t, "")
	if _, view, _ := getVaultSettings(t, s); !view.VaultNone {
		t.Fatalf("no vault is not said: %+v", view)
	}
	code, body := postSettings(t, s, `{"vault_credential":{"op":"init"}}`)
	if code != http.StatusOK {
		t.Fatalf("init: %d (%s)", code, body)
	}
	key := filepath.Join(filepath.Dir(path), "vault.key")
	fi, err := os.Stat(key)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	if s.Cfg.Vault.KeyFile != key {
		t.Fatalf("config: %q", s.Cfg.Vault.KeyFile)
	}
	saved, err := config.Load(s.ConfigPath)
	if err != nil || saved.Vault.KeyFile != key {
		t.Fatalf("saved config: %+v %v", saved.Vault, err)
	}
	if code, body := postSettings(t, s, `{"vault_credential":{"op":"add","username":"me","password":"pw","sites":"x.com"}}`); code != http.StatusOK {
		t.Fatalf("add to the new vault: %d (%s)", code, body)
	}
	if _, view, _ := getVaultSettings(t, s); view.VaultNone || len(view.Vault) != 1 {
		t.Fatalf("after: %+v", view)
	}
	if code, _ := postSettings(t, s, `{"vault_credential":{"op":"init"}}`); code != http.StatusConflict {
		t.Fatalf("a second vault: %d", code)
	}
}
