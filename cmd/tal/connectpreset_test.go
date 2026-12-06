package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"talaria/internal/config"
	"talaria/internal/mcp"
	"talaria/internal/oauth/oauthtest"
	"talaria/internal/vault"
)

const presetNote = "NOTE: what runs on its own"

// presetRig points the built-in "notion" at a fake service, and gives back the saves `tal connect` made.
func presetRig(t *testing.T) (*oauthtest.Server, *config.Config, string, *[]*config.Config, func(bool) connectDeps) {
	t.Helper()
	s := connectorServer(t)
	t.Cleanup(mcp.SetPresets([]mcp.Preset{{Name: "notion", Label: "Notion", URL: s.MCPURL(), Note: presetNote}}))
	home := t.TempDir()
	cfg := &config.Config{MCPServers: map[string]mcp.Server{"plain": {Command: "true"}}}
	vault.ForTests(t)
	setUpVault(t, cfg, home)
	var saves []*config.Config
	deps := func(noBrowser bool) connectDeps {
		d := fakeDeps(nil)(noBrowser)
		d.save = func(c *config.Config) error {
			cp := *c
			cp.MCPServers = map[string]mcp.Server{}
			for k, v := range c.MCPServers {
				cp.MCPServers[k] = v
			}
			saves = append(saves, &cp)
			return nil
		}
		return d
	}
	return s, cfg, home, &saves, deps
}

func connectWith(cfg *config.Config, home string, deps func(bool) connectDeps, args ...string) (string, error) {
	var out strings.Builder
	err := runConnect(context.Background(), cfg, home, args, nil, &out, deps)
	return out.String(), err
}

func TestConnectSetsUpABuiltInServiceByName(t *testing.T) {
	_, cfg, home, saves, deps := presetRig(t)

	out, err := connectWith(cfg, home, deps, "notion")
	if err != nil {
		t.Fatalf("%q %v", out, err)
	}
	for _, want := range []string{"signed in to notion.", `added "notion"`, "reading only on its own", "connected: 2 tools (1 run without asking, 1 ask first)", presetNote} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Every call asks") {
		t.Errorf("the entry already reads on its own:\n%s", out)
	}
	if len(*saves) != 1 {
		t.Fatalf("the config was written %d times", len(*saves))
	}
	got := (*saves)[0].MCPServers["notion"]
	if got.OAuth == nil || got.Permissions != mcp.PermReads || got.URL == "" || got.Trusted || len(got.AutoApprove) > 0 {
		t.Errorf("saved entry: %+v", got)
	}
	if _, kept := (*saves)[0].MCPServers["plain"]; !kept {
		t.Error("the other servers were dropped")
	}
	v, _ := vault.Open(vaultPath(home), passphrase, nil)
	if c, ok := v.Get("oauth.notion"); !ok || c.OAuth == nil || c.OAuth.AccessToken == "" {
		t.Errorf("the sign-in was not kept: %+v %v", c, ok)
	}

	// Once it is in the config it is an ordinary server: the listing shows it and nothing is offered twice.
	list, _ := connectWith(cfg, home, deps)
	if !strings.Contains(list, "notion") || !strings.Contains(list, "signed in") || strings.Contains(list, "not set up") {
		t.Errorf("%q", list)
	}
}

func TestAServerAlreadyInTheConfigIsNotReplacedByThePreset(t *testing.T) {
	s, cfg, home, saves, deps := presetRig(t)
	cfg.MCPServers["notion"] = mcp.Server{URL: s.MCPURL(), OAuth: &mcp.OAuthConfig{}, Permissions: mcp.PermAsk}

	out, err := connectWith(cfg, home, deps, "notion")
	if err != nil || len(*saves) != 0 || strings.Contains(out, "added") {
		t.Fatalf("saves=%d %q %v", len(*saves), out, err)
	}
	if cfg.MCPServers["notion"].Permissions != mcp.PermAsk {
		t.Error("the person's own entry was changed")
	}
	if !strings.Contains(out, "Every call asks") {
		t.Errorf("their own setting is respected:\n%s", out)
	}
}

func TestNothingIsAddedUntilSigningInWorks(t *testing.T) {
	_, cfg, home, saves, deps := presetRig(t)

	// The vault that keeps the sign-in cannot be opened.
	t.Setenv("TALARIA_VAULT_PASSPHRASE", "")
	if _, err := connectWith(cfg, home, deps, "notion"); err == nil {
		t.Fatal("no passphrase, no sign-in")
	}
	t.Setenv("TALARIA_VAULT_PASSPHRASE", passphrase)

	// The person never finishes signing in.
	ctx, cancel := context.WithCancel(context.Background())
	out := &safeBuffer{}
	noBrowser := func(bool) connectDeps {
		d := deps(true)
		d.open = nil
		d.paste = func(context.Context) (string, error) { return "", errors.New("closed") }
		return d
	}
	done := make(chan error, 1)
	go func() { done <- runConnect(ctx, cfg, home, []string{"notion", "-no-browser"}, nil, out, noBrowser) }()
	for i := 0; i < 200 && !strings.Contains(out.String(), "/authorize?"); i++ {
		waitABit()
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("an unfinished sign-in is an error")
	}
	if len(*saves) != 0 {
		t.Error("the config was written before the sign-in worked")
	}
	if _, in := cfg.MCPServers["notion"]; in {
		t.Error("the server was added to the config in memory")
	}
}

func TestAConfigThatCannotBeWrittenKeepsTheSignInAndPrintsTheEntry(t *testing.T) {
	_, cfg, home, _, deps := presetRig(t)
	failing := func(nb bool) connectDeps {
		d := deps(nb)
		d.save = func(*config.Config) error { return errors.New("read-only file system") }
		return d
	}
	out, err := connectWith(cfg, home, failing, "notion")
	if err != nil || !strings.Contains(out, "signed in to notion.") || !strings.Contains(out, "read-only file system") || !strings.Contains(out, `"notion":{"url":`) {
		t.Fatalf("%q %v", out, err)
	}
	noSave := func(nb bool) connectDeps {
		d := deps(nb)
		d.save = nil
		return d
	}
	delete(cfg.MCPServers, "notion")
	if out, err := connectWith(cfg, home, noSave, "notion"); err != nil || !strings.Contains(out, "add this under") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestTheListingOffersBuiltInServicesNotYetSetUp(t *testing.T) {
	_, cfg, home, _, deps := presetRig(t)
	out, err := connectWith(cfg, home, deps)
	if err != nil || !strings.Contains(out, "notion") || !strings.Contains(out, "tal connect notion") || strings.Contains(out, "plain") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestAnUnknownNameSaysWhatIsBuiltIn(t *testing.T) {
	_, cfg, home, _, deps := presetRig(t)
	if _, err := connectWith(cfg, home, deps, "nope"); err == nil || !strings.Contains(err.Error(), "built in: notion") {
		t.Fatalf("%v", err)
	}
	// Signing out of one that was never set up is not a way to add it.
	if _, err := connectWith(cfg, home, deps, "disconnect", "notion"); err == nil || !strings.Contains(err.Error(), "no MCP server named") {
		t.Fatalf("%v", err)
	}
}
