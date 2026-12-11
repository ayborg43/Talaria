package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talaria/internal/execenv"
)

// fakeGH puts a gh on PATH that signs in when its device code has been "entered": the test touches a file for that.
func fakeGH(t *testing.T) (entered string) {
	t.Helper()
	bin := t.TempDir()
	state := t.TempDir()
	entered = filepath.Join(state, "entered")
	script := `#!/bin/sh
case "$1 $2" in
"auth status") if [ -f ` + state + `/signed ]; then echo "✓ Logged in to github.com account octo (keyring)"; exit 0; fi; echo "not logged in" >&2; exit 1;;
"auth setup-git") exit 0;;
"auth login")
  echo "! First copy your one-time code: AB12-CD34"
  echo "Open this URL to continue in your web browser: https://github.com/login/device"
  i=0; while [ ! -f ` + entered + ` ]; do sleep 0.1; i=$((i+1)); [ $i -gt 100 ] && { echo "timed out" >&2; exit 1; }; done
  touch ` + state + `/signed; exit 0;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TMPDIR", t.TempDir())
	return entered
}

func TestSignInGivesACodeAndFinishes(t *testing.T) {
	entered := fakeGH(t)
	var told []string
	reg := NewRegistry()
	RegisterGitSignIn(reg, execenv.Local{}, func(title, body string) { told = append(told, title+" | "+body) })
	tl, _ := reg.Get("git_signin")
	if tl.NeedsApproval {
		t.Fatal("starting a sign-in should not ask: the person approves on GitHub")
	}
	run := func(args string) (string, error) { return tl.Run(context.Background(), json.RawMessage(args)) }

	out, err := run(`{}`)
	if err != nil || !strings.Contains(out, "AB12-CD34") || !strings.Contains(out, "https://github.com/login/device") {
		t.Fatalf("start: %q %v", out, err)
	}
	if len(told) != 1 || !strings.Contains(told[0], "AB12-CD34") {
		t.Fatalf("the person should be sent the code: %v", told)
	}
	if out, _ = run(`{"check":true}`); !strings.Contains(out, "still waiting") {
		t.Fatalf("check while waiting: %q", out)
	}
	// Asking again while one waits gives the same code rather than a second sign-in.
	if out, _ = run(`{}`); !strings.Contains(out, "AB12-CD34") {
		t.Fatalf("again while waiting: %q", out)
	}
	os.WriteFile(entered, nil, 0o644)
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, err = run(`{"check":true}`)
		if err == nil && strings.Contains(out, "signed in to github.com as octo") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never signed in: %q %v", out, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if out, _ = run(`{}`); !strings.Contains(out, "signed in") {
		t.Fatalf("once signed in, it says so: %q", out)
	}
	if _, err := run(`{"host":"evil; rm -rf /"}`); err == nil {
		t.Fatal("a host that is not a name should be refused")
	}
}

func TestSignInWithoutGH(t *testing.T) {
	t.Setenv("PATH", t.TempDir()+":/bin:/usr/bin") // sh, but no gh
	reg := NewRegistry()
	RegisterGitSignIn(reg, execenv.Local{}, nil)
	tl, _ := reg.Get("git_signin")
	if _, err := tl.Run(context.Background(), json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "gh is not installed") {
		t.Fatalf("without gh: %v", err)
	}
}
