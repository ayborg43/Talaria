package execenv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRootedKeepsFilesInItsFolder(t *testing.T) {
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) })
	os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("outside"), 0o600)

	r, err := NewRooted(Local{}, "projects/pa")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if names, err := r.ListDir(ctx, "."); err != nil || len(names) != 0 {
		t.Fatalf("an empty project lists %q, %v", names, err)
	}
	if err := r.WriteFile(ctx, "notes/plan.md", []byte("plan")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "projects", "pa", "notes", "plan.md")); err != nil || string(b) != "plan" {
		t.Fatalf("written to the wrong place: %q, %v", b, err)
	}
	if b, _, err := r.ReadFile(ctx, "./notes/../notes/plan.md", 100); err != nil || string(b) != "plan" {
		t.Fatalf("read %q, %v", b, err)
	}
	for _, p := range []string{"../../secret.txt", "..", filepath.Join(dir, "secret.txt"), "/etc/passwd", "~/.ssh/id_rsa", "notes/../../pb/x"} {
		if _, _, err := r.ReadFile(ctx, p, 100); !errors.Is(err, ErrOutsideRoot) {
			t.Errorf("%s: read with %v", p, err)
		}
		if err := r.WriteFile(ctx, p, []byte("x")); !errors.Is(err, ErrOutsideRoot) {
			t.Errorf("%s: written with %v", p, err)
		}
	}
	res, err := r.Shell(ctx, "pwd && ls notes", 10*time.Second)
	if err != nil || !strings.Contains(res.Output, filepath.Join("projects", "pa")) || !strings.Contains(res.Output, "plan.md") {
		t.Fatalf("shell ran in the wrong place: %+v, %v", res, err)
	}
	if !strings.Contains(r.Describe(), "projects/pa") || r.Inner() == nil {
		t.Fatal(r.Describe())
	}
	for _, bad := range []string{"", ".", "/abs", "../up", ".."} {
		if _, err := NewRooted(Local{}, bad); err == nil {
			t.Errorf("root %q was accepted", bad)
		}
	}
}
