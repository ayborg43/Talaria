package execenv

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// Rooted is an environment seen from one folder inside it, such as a project's: the file tools read, write and list
// only below Root, and shell commands start there. Root is relative to the environment's own working folder, so it
// means the same on this machine, in the workspace container or over SSH.
//
// Like Fence, it is a boundary for the file tools only. A shell command can still cd elsewhere: that is why shell asks
// first, and a task that nobody watches cannot use it unless it was allowed to.
type Rooted struct {
	Env  Env
	Root string // slash-separated, relative, without ".."
}

// ErrOutsideRoot is what a path outside the folder gets.
var ErrOutsideRoot = errors.New("this work keeps to its project's folder: use a path inside it (a relative path starts there)")

// NewRooted checks root and wraps env in it.
func NewRooted(env Env, root string) (*Rooted, error) {
	r := path.Clean(strings.ReplaceAll(root, "\\", "/"))
	if r == "." || path.IsAbs(r) || r == ".." || strings.HasPrefix(r, "../") {
		return nil, fmt.Errorf("a project folder must be a relative path below the working folder, not %q", root)
	}
	return &Rooted{Env: env, Root: r}, nil
}

// Inner is the environment the folder is in, for what needs the environment itself (its browser).
func (r *Rooted) Inner() Env { return r.Env }

func (r *Rooted) Describe() string { return r.Env.Describe() + ", in the folder " + r.Root }
func (r *Rooted) Remote() bool     { return r.Env.Remote() }
func (r *Rooted) Close()           {} // the environment is shared; it is not this folder's to close

// in maps a path the model gave to one inside the folder, or refuses it.
func (r *Rooted) in(p string) (string, error) {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		p = "."
	}
	if strings.HasPrefix(p, "~") {
		return "", ErrOutsideRoot
	}
	if path.IsAbs(p) {
		// An absolute path is accepted only if it spells this folder out from the working folder's root, which the
		// model cannot know; anything else is outside.
		return "", ErrOutsideRoot
	}
	clean := path.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", ErrOutsideRoot
	}
	return path.Join(r.Root, clean), nil
}

func (r *Rooted) ReadFile(ctx context.Context, p string, limit int) ([]byte, bool, error) {
	q, err := r.in(p)
	if err != nil {
		return nil, false, err
	}
	return r.Env.ReadFile(ctx, q, limit)
}

func (r *Rooted) WriteFile(ctx context.Context, p string, data []byte) error {
	q, err := r.in(p)
	if err != nil {
		return err
	}
	return r.Env.WriteFile(ctx, q, data)
}

func (r *Rooted) ListDir(ctx context.Context, p string) ([]string, error) {
	q, err := r.in(p)
	if err != nil {
		return nil, err
	}
	names, err := r.Env.ListDir(ctx, q)
	if err != nil && (p == "" || p == ".") {
		return []string{}, nil // the folder is made when something is first written to it
	}
	return names, err
}

// Shell runs command in the folder, making it first.
func (r *Rooted) Shell(ctx context.Context, command string, timeout time.Duration) (ShellResult, error) {
	q := "'" + strings.ReplaceAll(r.Root, "'", `'\''`) + "'"
	return r.Env.Shell(ctx, "mkdir -p "+q+" && cd "+q+" && "+command, timeout)
}
