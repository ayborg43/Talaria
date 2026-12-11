package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/execenv"
)

// gitRig is a "remote" (a bare repository with main) and a project folder the tools work in, as a project's staff do.
type gitRig struct {
	t      *testing.T
	reg    *Registry
	remote string
	work   string // the working folder; the project folder is projects/p1 below it
	env    execenv.Env
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newGitRig(t *testing.T) *gitRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	gitLocalRemotes = true
	t.Cleanup(func() { gitLocalRemotes = false })
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	seed := filepath.Join(root, "seed")
	sh(t, root, "git", "init", "-q", "--bare", "-b", "main", remote)
	sh(t, root, "git", "init", "-q", "-b", "main", seed)
	os.WriteFile(filepath.Join(seed, "README.md"), []byte("hello\n"), 0o644)
	sh(t, seed, "git", "add", ".")
	sh(t, seed, "git", "commit", "-q", "-m", "first")
	sh(t, seed, "git", "push", "-q", remote, "main")
	work := filepath.Join(root, "work")
	os.MkdirAll(work, 0o755)
	t.Chdir(work)
	env, err := execenv.NewRooted(execenv.Local{}, "projects/p1")
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	RegisterGitIn(reg, env, "")
	return &gitRig{t: t, reg: reg, remote: remote, work: work, env: env}
}

func (g *gitRig) call(name string, args map[string]any) (string, error) {
	g.t.Helper()
	raw, _ := json.Marshal(args)
	tl, ok := g.reg.Get(name)
	if !ok {
		g.t.Fatalf("no tool %s", name)
	}
	return tl.Run(context.Background(), raw)
}

func (g *gitRig) must(name string, args map[string]any) string {
	g.t.Helper()
	out, err := g.call(name, args)
	if err != nil {
		g.t.Fatalf("%s: %v", name, err)
	}
	return out
}

func TestGitCloneCommitAndPush(t *testing.T) {
	g := newGitRig(t)
	out := g.must("git_clone", map[string]any{"url": g.remote, "dir": "app"})
	if !strings.Contains(out, "work goes to main") {
		t.Fatalf("clone status: %s", out)
	}
	if _, err := os.Stat(filepath.Join(g.work, "projects/p1/app/README.md")); err != nil {
		t.Fatalf("the clone should be in the project's folder: %v", err)
	}
	g.must("git_write", map[string]any{"dir": "app", "path": "src/main.go", "content": "package main\n"})
	if _, err := g.call("git_commit", map[string]any{"dir": "app", "message": "add main"}); err == nil || !strings.Contains(err.Error(), "main") {
		t.Fatalf("committing on main should be refused: %v", err)
	}
	if _, err := g.call("git_commit", map[string]any{"dir": "app", "message": "x", "branch": "main"}); err == nil {
		t.Fatal("branch main should be refused")
	}
	out = g.must("git_commit", map[string]any{"dir": "app", "message": "add main", "branch": "feat/main"})
	if !strings.Contains(out, "committed on feat/main") || !strings.Contains(out, "src/main.go") {
		t.Fatalf("commit: %s", out)
	}
	if d := g.must("git_diff", map[string]any{"dir": "app", "branch": true}); !strings.Contains(d, "+package main") {
		t.Fatalf("branch diff: %s", d)
	}
	if out = g.must("git_commit", map[string]any{"dir": "app", "message": "again"}); !strings.Contains(out, "nothing to commit") {
		t.Fatalf("a commit with no change: %s", out)
	}
	// A secret is never committed, and is left out of the index.
	g.must("git_write", map[string]any{"dir": "app", "path": ".env", "content": "KEY=1"})
	if _, err := g.call("git_commit", map[string]any{"dir": "app", "message": "env"}); err == nil || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("a .env should be refused: %v", err)
	}
	os.Remove(filepath.Join(g.work, "projects/p1/app/.env"))

	tl, _ := g.reg.Get("git_pr")
	if !tl.NeedsApproval || tl.Risk&RiskPosts == 0 {
		t.Fatal("git_pr must ask first, as a post")
	}
	desc := tl.Describe(json.RawMessage(`{"dir":"app","branch":"feat/main","title":"Add main"}`))
	if !strings.Contains(desc, "into main") || !strings.Contains(desc, "src/main.go") {
		t.Fatalf("the approval should show the base and files: %s", desc)
	}
	if _, err := g.call("git_pr", map[string]any{"dir": "app", "branch": "other", "title": "x"}); err == nil || !strings.Contains(err.Error(), "nothing was pushed") {
		t.Fatalf("a branch other than the clone's should be refused: %v", err)
	}
	out, err := g.call("git_pr", map[string]any{"dir": "app", "branch": "feat/main", "title": "Add main", "body": "it's new"})
	if err != nil {
		t.Fatalf("pr: %v", err)
	}
	if !strings.Contains(out, "pushed feat/main") {
		t.Fatalf("pr output: %s", out)
	}
	if got := sh(t, g.remote, "git", "log", "--format=%s", "feat/main"); !strings.Contains(got, "add main") {
		t.Fatalf("the branch should be on the remote: %s", got)
	}
	if got := sh(t, g.remote, "git", "log", "--format=%s", "main"); strings.Contains(got, "add main") {
		t.Fatal("main must not have the work")
	}
	// Cloning again catches up rather than failing.
	if out = g.must("git_clone", map[string]any{"url": g.remote, "dir": "app"}); !strings.Contains(out, "fetched") {
		t.Fatalf("clone again: %s", out)
	}
}

func TestGitRefusesWhatItShouldNot(t *testing.T) {
	g := newGitRig(t)
	g.must("git_clone", map[string]any{"url": g.remote, "dir": "app"})
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"git_write", map[string]any{"dir": "app", "path": ".git/hooks/pre-commit", "content": "x"}},
		{"git_write", map[string]any{"dir": "app", "path": "../escape.txt", "content": "x"}},
		{"git_write", map[string]any{"dir": "../..", "path": "x", "content": "x"}},
		{"git_status", map[string]any{"dir": "nope"}},
		{"git_commit", map[string]any{"dir": "app", "message": "x", "branch": "--force"}},
		{"git_clone", map[string]any{"url": "ext::sh -c touch% /tmp/pwned"}},
		{"git_clone", map[string]any{"url": "https://user:tok@github.com/a/b"}},
		{"git_clone", map[string]any{"url": "-uhelp"}},
	} {
		if _, err := g.call(c.tool, c.args); err == nil {
			t.Errorf("%s %v should be refused", c.tool, c.args)
		}
	}
	// A folder inside the clone is not a clone of its own.
	os.MkdirAll(filepath.Join(g.work, "projects/p1/app/sub"), 0o755)
	if _, err := g.call("git_status", map[string]any{"dir": "app/sub"}); err == nil {
		t.Error("a folder inside a clone should not pass as one")
	}
	tl, _ := g.reg.Get("git_write")
	if tl.NeedsApprovalFor(json.RawMessage(`{"path":"src/a.go"}`)) {
		t.Error("in a project's folder a plain file should not ask")
	}
	if !tl.NeedsApprovalFor(json.RawMessage(`{"path":".github/workflows/ci.yml"}`)) {
		t.Error("a CI workflow should ask")
	}
	outside := NewRegistry()
	RegisterGitIn(outside, execenv.Local{}, "")
	if tl, _ := outside.Get("git_write"); !tl.NeedsApprovalFor(json.RawMessage(`{"path":"src/a.go"}`)) {
		t.Error("outside a project's folder writing should ask")
	}
}

func TestCloneURLsAndNames(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://github.com/a/b": true, "git@github.com:a/b.git": true, "ssh://git@host/a/b": true,
		"http://github.com/a/b": false, "file:///tmp/x": false, "/tmp/x": false, "https://x@github.com/a/b": false,
	} {
		if err := checkCloneURL(u); (err == nil) != ok {
			t.Errorf("%s: %v", u, err)
		}
	}
	if d := cloneDir("git@github.com:a/my-app.git"); d != "my-app" {
		t.Errorf("cloneDir: %q", d)
	}
	if w := webRepo("git@github.com:a/b.git"); w != "https://github.com/a/b" {
		t.Errorf("webRepo: %q", w)
	}
}
