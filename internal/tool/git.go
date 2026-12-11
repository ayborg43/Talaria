package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"talaria/internal/execenv"
)

// The git tools let an agent work on a code repository the way a person would: clone it, change files, commit on a
// branch of its own, and open a pull request for someone to review. Only the last step reaches anyone else, so it is
// the one that asks; in a project's folder the rest run without asking, as git can put any of it back.
//
// Every command runs with the repository's hooks and file monitor turned off, so nothing in a clone runs by itself,
// and never prompts for a password: signing in is set up once on the machine (gh auth login and gh auth setup-git).

const (
	gitQuick   = 60 * time.Second
	gitSlow    = 5 * time.Minute
	maxGitDiff = 24 << 10
	maxGitFile = 512 << 10
	maxPRBody  = 8000
)

// gitLocalRemotes lets tests clone from a folder. Real work clones only over https or ssh.
var gitLocalRemotes = false

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func gitPrefix() string {
	p := "GIT_TERMINAL_PROMPT=0 GIT_OPTIONAL_LOCKS=0 git -c core.hooksPath=/dev/null -c core.fsmonitor=false -c protocol.ext.allow=never"
	if !gitLocalRemotes {
		p += " -c protocol.file.allow=never"
	}
	return p
}

// gitRun runs one command line, failing with the end of its output when it does.
func gitRun(ctx context.Context, env execenv.Env, timeout time.Duration, command string) (string, error) {
	res, err := env.Shell(ctx, command, timeout)
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(res.Output)
	switch {
	case res.TimedOut:
		return out, fmt.Errorf("it took longer than %s and was stopped: %s", timeout, gitTail(out))
	case res.ExitCode != 0:
		if out == "" {
			out = fmt.Sprintf("exit status %d", res.ExitCode)
		}
		return out, errors.New(gitTail(out))
	}
	return out, nil
}

func gitTail(s string) string {
	if r := []rune(s); len(r) > 1500 {
		return "…" + string(r[len(r)-1500:])
	}
	return s
}

// gitRel checks a path the model gave: relative, staying below where it starts, not an option.
func gitRel(p, what string) (string, error) {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return "", fmt.Errorf("%s is needed", what)
	}
	c := path.Clean(p)
	if path.IsAbs(c) || strings.HasPrefix(c, "~") || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, "-") {
		return "", fmt.Errorf("%s must be a relative path below the working folder, not %q", what, p)
	}
	return c, nil
}

type gitRepo struct {
	env execenv.Env
	dir string
}

func (g gitRepo) git(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	parts := []string{gitPrefix(), "-C", shq(g.dir)}
	for _, a := range args {
		parts = append(parts, shq(a))
	}
	return gitRun(ctx, g.env, timeout, strings.Join(parts, " "))
}

// openRepo is the clone at dir, which must be the top of one: a folder inside some other repository is not it.
func openRepo(ctx context.Context, env execenv.Env, dir string) (gitRepo, error) {
	d, err := gitRel(dir, "dir")
	if err != nil {
		return gitRepo{}, err
	}
	g := gitRepo{env: env, dir: d}
	prefix, err := g.git(ctx, gitQuick, "rev-parse", "--show-prefix")
	if err != nil {
		return gitRepo{}, fmt.Errorf("%s is not a git clone: use git_clone first", d)
	}
	if prefix != "" {
		return gitRepo{}, fmt.Errorf("%s is not the top folder of a clone: give the folder git_clone made", d)
	}
	return g, nil
}

// defaultBranch is the branch the remote's work goes to (main, master), or "" if it cannot be told.
func (g gitRepo) defaultBranch(ctx context.Context) string {
	if out, err := g.git(ctx, gitQuick, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return strings.TrimPrefix(out, "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := g.git(ctx, gitQuick, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b); err == nil {
			return b
		}
	}
	return ""
}

func (g gitRepo) current(ctx context.Context) string {
	out, _ := g.git(ctx, gitQuick, "branch", "--show-current")
	return out
}

func (g gitRepo) origin(ctx context.Context) string {
	out, _ := g.git(ctx, gitQuick, "remote", "get-url", "origin")
	return out
}

// checkBranch refuses a name git would not take as a branch, or one that would be read as an option.
func (g gitRepo) checkBranch(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") || len(name) > 100 {
		return fmt.Errorf("%q is not a usable branch name", name)
	}
	if _, err := g.git(ctx, gitQuick, "check-ref-format", "--branch", name); err != nil {
		return fmt.Errorf("%q is not a usable branch name", name)
	}
	return nil
}

var sshRemote = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._/~-]+$`)

// checkCloneURL accepts https and ssh addresses with no password or token in them.
func checkCloneURL(u string) error {
	u = strings.TrimSpace(u)
	switch {
	case strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "ssh://"):
		p, err := url.Parse(u)
		if err != nil || p.Host == "" {
			return fmt.Errorf("%q is not a repository address", u)
		}
		if _, has := p.User.Password(); has || (strings.HasPrefix(u, "https://") && p.User != nil) {
			return errors.New("put no name, password or token in the address: signing in is set up on the machine (gh auth login)")
		}
		return nil
	case sshRemote.MatchString(u):
		return nil
	case gitLocalRemotes && (strings.HasPrefix(u, "/") || strings.HasPrefix(u, "file://")):
		return nil
	}
	return fmt.Errorf("clone over https (https://github.com/owner/repo) or ssh (git@github.com:owner/repo), not %q", u)
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// cloneDir is the folder a clone of u goes to when none is given: the repository's name.
func cloneDir(u string) string {
	u = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	if !repoName.MatchString(u) || strings.HasPrefix(u, ".") || strings.HasPrefix(u, "-") {
		return ""
	}
	return u
}

// secretName says whether a file's name says it holds secrets, which must never be committed.
func secretName(p string) bool {
	base := strings.ToLower(path.Base(p))
	switch {
	case base == ".env" || (strings.HasPrefix(base, ".env.") && !strings.Contains(base, "example") && !strings.Contains(base, "sample") && !strings.Contains(base, "template")):
		return true
	case strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") || strings.HasSuffix(base, ".p12") || strings.HasSuffix(base, ".pfx"):
		return true
	case strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") || strings.HasPrefix(base, "id_ecdsa"):
		return true
	case base == "credentials.json" || base == ".npmrc" || base == ".pypirc" || base == ".netrc":
		return true
	}
	return false
}

// webRepo turns a GitHub remote into its web address, or "" for another host.
func webRepo(remote string) string {
	r := strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	switch {
	case strings.HasPrefix(r, "https://github.com/"):
		return r
	case strings.HasPrefix(r, "git@github.com:"):
		return "https://github.com/" + strings.TrimPrefix(r, "git@github.com:")
	case strings.HasPrefix(r, "ssh://git@github.com/"):
		return "https://github.com/" + strings.TrimPrefix(r, "ssh://git@github.com/")
	}
	return ""
}

// RegisterGitIn adds the git tools, working in env. In a project's folder (rooted) writing and committing run without
// asking; elsewhere writing a file asks as write_file does.
func RegisterGitIn(r *Registry, env execenv.Env, where string) {
	_, rooted := env.(*execenv.Rooted)
	dirHelp := `"dir":{"type":"string","description":"the clone's folder, as git_clone made it"}`

	r.Register(Tool{
		Name: "git_clone",
		Description: "Clone a git repository to work on it, or bring a clone already there up to date with its remote. " +
			"Then change files with git_write, save the work on a branch with git_commit, and propose it with git_pr." + where,
		Schema: json.RawMessage(`{"type":"object","properties":{
			"url":{"type":"string","description":"https://github.com/owner/repo or git@github.com:owner/repo"},
			"dir":{"type":"string","description":"the folder to clone into; left out, the repository's name"}},"required":["url"]}`),
		Untrusted: true,                                       // what is in the repository was written by someone else
		Egress:    func(json.RawMessage) bool { return true }, // the address itself goes out
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct{ URL, Dir string }
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			a.URL = strings.TrimSpace(a.URL)
			if err := checkCloneURL(a.URL); err != nil {
				return "", err
			}
			if strings.TrimSpace(a.Dir) == "" {
				if a.Dir = cloneDir(a.URL); a.Dir == "" {
					return "", errors.New("give dir: the repository's name could not be read from the address")
				}
			}
			dir, err := gitRel(a.Dir, "dir")
			if err != nil {
				return "", err
			}
			if g, err := openRepo(ctx, env, dir); err == nil { // already here: catch up
				if strings.TrimSuffix(g.origin(ctx), ".git") != strings.TrimSuffix(a.URL, ".git") {
					return "", fmt.Errorf("%s is already a clone of %s: give another dir", dir, g.origin(ctx))
				}
				if _, err := g.git(ctx, gitSlow, "fetch", "--prune", "origin"); err != nil {
					return "", fmt.Errorf("could not fetch: %w", err)
				}
				def, cur := g.defaultBranch(ctx), g.current(ctx)
				note := "fetched the latest from origin"
				if def != "" && cur == def {
					if _, err := g.git(ctx, gitQuick, "merge", "--ff-only", "origin/"+def); err != nil {
						note += "; " + def + " could not be brought up to date: " + err.Error()
					} else {
						note += " and brought " + def + " up to date"
					}
				}
				return note + "\n" + gitStatus(ctx, g), nil
			}
			cmd := gitPrefix() + " clone --filter=blob:none -- " + shq(a.URL) + " " + shq(dir)
			if _, err := gitRun(ctx, env, gitSlow, cmd); err != nil {
				return "", fmt.Errorf("could not clone: %w%s", err, signInHint(err))
			}
			g, err := openRepo(ctx, env, dir)
			if err != nil {
				return "", err
			}
			return "cloned into " + dir + "\n" + gitStatus(ctx, g), nil
		},
	})

	r.Register(Tool{
		Name:        "git_status",
		Description: "Show a clone's branch, the branch its work goes to, how many commits are not there yet, and the files changed but not committed." + where,
		Schema:      json.RawMessage(`{"type":"object","properties":{` + dirHelp + `},"required":["dir"]}`),
		Parallel:    true,
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct{ Dir string }
			json.Unmarshal(raw, &a)
			g, err := openRepo(ctx, env, a.Dir)
			if err != nil {
				return "", err
			}
			return gitStatus(ctx, g), nil
		},
	})

	r.Register(Tool{
		Name: "git_diff",
		Description: "Show what has changed in a clone: by default the changes not yet committed; with branch=true, everything on this branch " +
			"that is not on the branch its work goes to, which is what a pull request would propose." + where,
		Schema:   json.RawMessage(`{"type":"object","properties":{` + dirHelp + `,"branch":{"type":"boolean"}},"required":["dir"]}`),
		Parallel: true,
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Dir    string
				Branch bool
			}
			json.Unmarshal(raw, &a)
			g, err := openRepo(ctx, env, a.Dir)
			if err != nil {
				return "", err
			}
			var out string
			if a.Branch {
				def := g.defaultBranch(ctx)
				if def == "" {
					return "", errors.New("the branch this work goes to could not be told: the clone has no origin/main or origin/master")
				}
				out, err = g.git(ctx, gitQuick, "diff", "origin/"+def+"...HEAD")
			} else {
				out, err = g.git(ctx, gitQuick, "diff", "HEAD")
				if err == nil {
					if untracked, _ := g.git(ctx, gitQuick, "ls-files", "--others", "--exclude-standard"); untracked != "" {
						out += "\n\nNew files, not shown above:\n" + untracked
					}
				}
			}
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(out) == "" {
				return "no changes", nil
			}
			if len(out) > maxGitDiff {
				out = out[:maxGitDiff] + "\n[cut: the diff is longer; read the files themselves]"
			}
			return out, nil
		},
	})

	r.Register(Tool{
		Name: "git_write",
		Description: "Write a file in a clone, creating folders as needed and replacing what was there. Git keeps what it replaced, so it can be put back. " +
			"Files inside .git cannot be written." + where,
		Schema: json.RawMessage(`{"type":"object","properties":{` + dirHelp + `,
			"path":{"type":"string","description":"the file's path inside the clone"},
			"content":{"type":"string"}},"required":["dir","path","content"]}`),
		NeedsApprovalFor: func(raw json.RawMessage) bool {
			var a struct{ Path string }
			json.Unmarshal(raw, &a)
			// Outside a project's folder this is any file on the computer, so it asks as write_file does; a file that
			// runs by itself (a dotfile, a CI workflow) asks everywhere.
			return !rooted || PersistencePath(a.Path)
		},
		Egress: func(raw json.RawMessage) bool {
			var a struct{ Path string }
			json.Unmarshal(raw, &a)
			return PersistencePath(a.Path)
		},
		Describe: func(raw json.RawMessage) string {
			var a struct{ Dir, Path, Content string }
			json.Unmarshal(raw, &a)
			return fmt.Sprintf("write %s in the clone %s (%d characters)", a.Path, a.Dir, len(a.Content))
		},
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct{ Dir, Path, Content string }
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			g, err := openRepo(ctx, env, a.Dir)
			if err != nil {
				return "", err
			}
			p, err := gitRel(a.Path, "path")
			if err != nil {
				return "", err
			}
			for _, part := range strings.Split(p, "/") {
				if strings.EqualFold(part, ".git") {
					return "", errors.New("files inside .git cannot be written")
				}
			}
			if len(a.Content) > maxGitFile {
				return "", fmt.Errorf("that is %d bytes; a file written here can be at most %d", len(a.Content), maxGitFile)
			}
			if err := env.WriteFile(ctx, path.Join(g.dir, p), []byte(a.Content)); err != nil {
				return "", err
			}
			return fmt.Sprintf("wrote %d bytes to %s in %s", len(a.Content), p, g.dir), nil
		},
	})

	r.Register(Tool{
		Name: "git_commit",
		Description: "Save every change in a clone as one commit on a branch of its own, never on the branch its work goes to (main). " +
			"Give branch to start or switch to one (for example fix/login-timeout); left out, it commits on the branch the clone is on. " +
			"Files whose names say they hold secrets (.env, keys) are refused. Nothing leaves the computer: git_pr does that." + where,
		Schema: json.RawMessage(`{"type":"object","properties":{` + dirHelp + `,
			"message":{"type":"string","description":"what the change does and why, as a commit message"},
			"branch":{"type":"string","description":"the branch to commit on"}},"required":["dir","message"]}`),
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct{ Dir, Message, Branch string }
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			msg := strings.TrimSpace(a.Message)
			if msg == "" || len(msg) > 4000 {
				return "", errors.New("a commit message of at most 4,000 characters is needed")
			}
			g, err := openRepo(ctx, env, a.Dir)
			if err != nil {
				return "", err
			}
			def, cur := g.defaultBranch(ctx), g.current(ctx)
			branch := strings.TrimSpace(a.Branch)
			if branch != "" && branch != cur {
				if err := g.checkBranch(ctx, branch); err != nil {
					return "", err
				}
				if def != "" && strings.EqualFold(branch, def) {
					return "", fmt.Errorf("work is never committed on %s: give a branch of its own", def)
				}
				if _, err := g.git(ctx, gitQuick, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
					_, err = g.git(ctx, gitQuick, "switch", branch)
					if err != nil {
						return "", fmt.Errorf("could not switch to %s: %w", branch, err)
					}
				} else if _, err := g.git(ctx, gitQuick, "switch", "-c", branch); err != nil {
					return "", fmt.Errorf("could not start %s: %w", branch, err)
				}
				cur = branch
			}
			if cur == "" {
				return "", errors.New("the clone is not on a branch: give branch")
			}
			if def != "" && cur == def {
				return "", fmt.Errorf("the clone is on %s, which work is never committed on: give branch, a new one for this work (for example fix/login-timeout)", def)
			}
			if _, err := g.git(ctx, gitQuick, "add", "-A"); err != nil {
				return "", err
			}
			staged, err := g.git(ctx, gitQuick, "diff", "--cached", "--name-only")
			if err != nil {
				return "", err
			}
			if staged == "" {
				return "nothing to commit: no file has changed", nil
			}
			var secrets []string
			for _, f := range strings.Split(staged, "\n") {
				if secretName(f) {
					secrets = append(secrets, f)
				}
			}
			if len(secrets) > 0 {
				g.git(ctx, gitQuick, "reset", "-q")
				return "", fmt.Errorf("not committed: %s looks like it holds secrets; add it to .gitignore (or remove it) and commit again", strings.Join(secrets, ", "))
			}
			args := []string{"commit", "-q", "-m", msg}
			if email, _ := g.git(ctx, gitQuick, "config", "user.email"); email == "" {
				args = append([]string{"-c", "user.name=Talaria", "-c", "user.email=talaria@localhost"}, args...)
			}
			if _, err := g.git(ctx, gitQuick, args...); err != nil {
				return "", fmt.Errorf("could not commit: %w", err)
			}
			out, _ := g.git(ctx, gitQuick, "show", "--stat", "--format=%h %s", "HEAD")
			return "committed on " + cur + ":\n" + gitTail(out), nil
		},
	})

	r.Register(Tool{
		Name: "git_pr",
		Description: "Push a clone's branch to its remote and open a pull request from it, for the person or the repository's owners to review. " +
			"Commit everything first. It never pushes to the branch the work goes to, and never forces. If the branch already has a pull request, " +
			"the push adds to it. Pushing and opening it need git and gh signed in on the machine; without gh, the branch is pushed and the link to open the pull request is given." + where,
		Schema: json.RawMessage(`{"type":"object","properties":{` + dirHelp + `,
			"branch":{"type":"string","description":"the branch to propose: the one the clone is on"},
			"title":{"type":"string","description":"the pull request's title"},
			"body":{"type":"string","description":"what it changes, why, and how it was tested"},
			"base":{"type":"string","description":"the branch to merge into; left out, the repository's main branch"},
			"draft":{"type":"boolean"}},"required":["dir","branch","title"]}`),
		NeedsApproval: true,
		Risk:          RiskPosts,
		Egress:        func(json.RawMessage) bool { return true },
		Describe: func(raw json.RawMessage) string {
			var a struct{ Dir, Branch, Title, Base string }
			json.Unmarshal(raw, &a)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			d := fmt.Sprintf("push the branch %q and open a pull request: %q", a.Branch, a.Title)
			g, err := openRepo(ctx, env, a.Dir)
			if err != nil {
				return d
			}
			base := strings.TrimSpace(a.Base)
			if base == "" {
				base = g.defaultBranch(ctx)
			}
			d = fmt.Sprintf("push the branch %q to %s and open a pull request into %s: %q", a.Branch, g.origin(ctx), base, a.Title)
			if base != "" {
				if stat, err := g.git(ctx, gitQuick, "diff", "--shortstat", "origin/"+base+"...HEAD"); err == nil && stat != "" {
					d += " (" + strings.TrimSpace(stat)
					if names, err := g.git(ctx, gitQuick, "diff", "--name-only", "origin/"+base+"...HEAD"); err == nil {
						files := strings.Split(names, "\n")
						if len(files) > 8 {
							files = append(files[:8], "…")
						}
						d += ": " + strings.Join(files, ", ")
					}
					d += ")"
				}
			}
			return d
		},
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Dir, Branch, Title, Body, Base string
				Draft                          bool
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			title := strings.TrimSpace(a.Title)
			if title == "" || len(title) > 200 {
				return "", errors.New("a title of at most 200 characters is needed")
			}
			if len(a.Body) > maxPRBody {
				return "", fmt.Errorf("the body can be at most %d characters", maxPRBody)
			}
			g, err := openRepo(ctx, env, a.Dir)
			if err != nil {
				return "", err
			}
			def, cur := g.defaultBranch(ctx), g.current(ctx)
			branch := strings.TrimSpace(a.Branch)
			if cur != branch {
				// What was approved is this branch: the clone may have moved on since it was asked for.
				return "", fmt.Errorf("the clone is on %q, not %q: nothing was pushed", cur, branch)
			}
			if err := g.checkBranch(ctx, branch); err != nil {
				return "", err
			}
			base := strings.TrimSpace(a.Base)
			if base == "" {
				base = def
			}
			if base == "" {
				return "", errors.New("give base: the branch to merge into could not be told")
			}
			if err := g.checkBranch(ctx, base); err != nil {
				return "", err
			}
			if strings.EqualFold(branch, base) || (def != "" && strings.EqualFold(branch, def)) {
				return "", fmt.Errorf("%s is where the work goes, so it is never pushed to: commit on a branch of its own", branch)
			}
			if dirty, _ := g.git(ctx, gitQuick, "status", "--porcelain"); dirty != "" {
				return "", errors.New("there are changes not committed: commit them with git_commit (or leave them out) first")
			}
			if n, err := g.git(ctx, gitQuick, "rev-list", "--count", "origin/"+base+"..HEAD"); err == nil && n == "0" {
				return "", fmt.Errorf("%s has nothing that is not already on %s", branch, base)
			}
			if _, err := g.git(ctx, gitSlow, "push", "-u", "origin", "refs/heads/"+branch+":refs/heads/"+branch); err != nil {
				return "", fmt.Errorf("could not push: %w%s", err, signInHint(err))
			}
			cd := "cd " + shq(g.dir) + " && GH_PROMPT_DISABLED=1 GIT_TERMINAL_PROMPT=0 "
			if _, err := gitRun(ctx, env, gitQuick, "command -v gh"); err != nil {
				msg := "pushed " + branch + ", but gh is not installed where this runs, so no pull request was opened"
				if web := webRepo(g.origin(ctx)); web != "" {
					msg += ". Open it here: " + web + "/compare/" + base + "..." + branch + "?expand=1"
				}
				return msg + "\nTitle: " + title + "\n" + a.Body, nil
			}
			if prURL, err := gitRun(ctx, env, gitQuick, cd+"gh pr view --json url -q .url "+shq(branch)); err == nil && strings.HasPrefix(prURL, "http") {
				return "pushed " + branch + "; its pull request was already open, and now has the new commits: " + prURL, nil
			}
			cmd := cd + "printf '%s' " + shq(a.Body) + " | gh pr create --title " + shq(title) + " --base " + shq(base) + " --head " + shq(branch) + " --body-file -"
			if a.Draft {
				cmd += " --draft"
			}
			out, err := gitRun(ctx, env, gitSlow, cmd)
			if err != nil {
				return "", fmt.Errorf("pushed %s, but the pull request could not be opened: %w%s", branch, err, signInHint(err))
			}
			lines := strings.Split(out, "\n")
			return "opened the pull request: " + strings.TrimSpace(lines[len(lines)-1]), nil
		},
	})
}

// gitStatus is a clone's state in a few lines.
func gitStatus(ctx context.Context, g gitRepo) string {
	var b strings.Builder
	def, cur := g.defaultBranch(ctx), g.current(ctx)
	fmt.Fprintf(&b, "folder: %s\nremote: %s\n", g.dir, g.origin(ctx))
	if cur == "" {
		cur = "(no branch)"
	}
	fmt.Fprintf(&b, "branch: %s", cur)
	if def != "" {
		fmt.Fprintf(&b, " (work goes to %s", def)
		if n, err := g.git(ctx, gitQuick, "rev-list", "--count", "origin/"+def+"..HEAD"); err == nil && n != "0" {
			fmt.Fprintf(&b, "; %s commits not on it yet", n)
		}
		b.WriteString(")")
	}
	b.WriteString("\n")
	st, _ := g.git(ctx, gitQuick, "status", "--short", "--untracked-files=all")
	if st == "" {
		b.WriteString("no changes waiting to be committed")
	} else {
		lines := strings.Split(st, "\n")
		if len(lines) > 60 {
			lines = append(lines[:60], fmt.Sprintf("… and %d more", len(lines)-60))
		}
		b.WriteString("changes not committed:\n" + strings.Join(lines, "\n"))
	}
	return b.String()
}

// signInHint adds how to sign in, when a failure looks like it was about that.
func signInHint(err error) string {
	low := strings.ToLower(err.Error())
	for _, s := range []string{"authentication", "could not read username", "permission denied", "403", "401", "gh auth login", "not logged", "terminal prompts disabled"} {
		if strings.Contains(low, s) {
			return ". Nothing is signed in to GitHub where this runs: call git_signin, which gives the person a one-time code to enter on GitHub (never ask them for a password or token)"
		}
	}
	return ""
}

// signInWait is how long git_signin waits for gh to show its one-time code.
var signInWait = 20 * time.Second

var (
	hostName   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,250}[A-Za-z0-9])?$`)
	deviceCode = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4}\b`)
	deviceURL  = regexp.MustCompile(`https://[^\s]+/login/device`)
	ghAccount  = regexp.MustCompile(`account (\S+)`)
)

// RegisterGitSignIn adds git_signin, which signs gh (and git through it) in to GitHub by a one-time code the person
// enters on GitHub's own page, so no password or token passes through the conversation. notify, if set, also sends
// the person the code, for work that nobody is watching; nil leaves it to the reply.
func RegisterGitSignIn(r *Registry, env execenv.Env, notify func(title, body string)) {
	where := ""
	if env.Remote() {
		where = " This runs in " + env.Describe() + ". That is not the user's computer."
	}
	r.Register(Tool{
		Name: "git_signin",
		Description: "Sign gh and git in to GitHub, when cloning a private repository or opening a pull request fails for want of a sign-in. " +
			"It never takes a password or token: it gives a one-time code that the person enters at GitHub's own page, and the person is sent it too. " +
			"Tell them the code and the address, then call again with check=true once they say they have done it (the code lasts about 15 minutes). " +
			"Never ask the person for a password or token instead." + where,
		Schema: json.RawMessage(`{"type":"object","properties":{
			"check":{"type":"boolean","description":"only say whether the sign-in is done, starting nothing"},
			"host":{"type":"string","description":"the GitHub host; left out, github.com"}}}`),
		Egress: func(json.RawMessage) bool { return true },
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Check bool
				Host  string
			}
			json.Unmarshal(raw, &a)
			host := strings.ToLower(strings.TrimSpace(a.Host))
			if host == "" {
				host = "github.com"
			}
			if !hostName.MatchString(host) || !strings.Contains(host, ".") {
				return "", fmt.Errorf("%q is not a host name", a.Host)
			}
			if _, err := gitRun(ctx, env, gitQuick, "command -v gh"); err != nil {
				return "", errors.New("gh is not installed where these tools run (" + env.Describe() + "), so signing in this way is not possible: " +
					"the person installs it there (https://cli.github.com) and then this can be tried again")
			}
			gh := "GH_PROMPT_DISABLED=1 GIT_TERMINAL_PROMPT=0 gh "
			if out, err := gitRun(ctx, env, gitQuick, gh+"auth status --hostname "+host); err == nil {
				gitRun(ctx, env, gitQuick, gh+"auth setup-git --hostname "+host) // so plain git uses it too; harmless when already done
				who := ""
				if m := ghAccount.FindStringSubmatch(out); m != nil {
					who = " as " + m[1]
				}
				return "signed in to " + host + who + ": git and gh can reach what that account can", nil
			}
			files := `d="${TMPDIR:-/tmp}"; log="$d/talaria-gh-signin-` + host + `.log"; pid="$d/talaria-gh-signin-` + host + `.pid"; `
			running := `[ -f "$pid" ] && kill -0 "$(cat "$pid")" 2>/dev/null`
			if a.Check {
				out, _ := gitRun(ctx, env, gitQuick, files+`if `+running+`; then echo RUNNING; fi; cat "$log" 2>/dev/null`)
				code, link := deviceCode.FindString(out), deviceURL.FindString(out)
				switch {
				case strings.HasPrefix(out, "RUNNING") && code != "":
					return fmt.Sprintf("not signed in yet: still waiting for the code %s to be entered at %s", code, orGitHub(link, host)), nil
				case strings.Contains(out, "talaria-signin-exit:"):
					return "", fmt.Errorf("the sign-in did not finish: %s. Call git_signin again for a new code", gitTail(signInLog(out)))
				}
				return "not signed in: no sign-in is under way. Call git_signin to start one", nil
			}
			start := files + `if ` + running + `; then echo RUNNING; exit 0; fi; umask 077; : > "$log"; ` +
				`nohup sh -c 'GH_BROWSER=true BROWSER=true ` + gh + `auth login --hostname ` + host + ` --git-protocol https --web </dev/null >>"$0" 2>&1 && ` +
				gh + `auth setup-git --hostname ` + host + ` >>"$0" 2>&1; echo "talaria-signin-exit:$?" >>"$0"' "$log" </dev/null >/dev/null 2>&1 & ` +
				`echo $! > "$pid"; echo STARTED`
			if _, err := gitRun(ctx, env, gitQuick, start); err != nil {
				return "", fmt.Errorf("could not start the sign-in: %w", err)
			}
			deadline := time.Now().Add(signInWait)
			for {
				out, _ := gitRun(ctx, env, gitQuick, files+`cat "$log" 2>/dev/null`)
				if code := deviceCode.FindString(out); code != "" {
					link := orGitHub(deviceURL.FindString(out), host)
					if notify != nil {
						notify("GitHub sign-in: enter "+code, "Open "+link+" and enter "+code+" to let Talaria's git tools use your GitHub account. It lasts about 15 minutes.")
					}
					return fmt.Sprintf("Sign-in started. Tell the person to open %s and enter the code %s (it lasts about 15 minutes); they approve it on GitHub's own page. "+
						"Then call git_signin with check=true. Once done, the tools where this runs can reach every repository that account can, until they sign out (gh auth logout) "+
						"or revoke it in GitHub's settings, under Applications.", link, code), nil
				}
				if strings.Contains(out, "talaria-signin-exit:") {
					return "", fmt.Errorf("the sign-in stopped before giving a code: %s", gitTail(signInLog(out)))
				}
				if time.Now().After(deadline) || ctx.Err() != nil {
					return "", errors.New("gh gave no code in time; call git_signin with check=true in a moment, or again to retry")
				}
				select {
				case <-ctx.Done():
				case <-time.After(500 * time.Millisecond):
				}
			}
		},
	})
}

func orGitHub(link, host string) string {
	if link != "" {
		return link
	}
	return "https://" + host + "/login/device"
}

// signInLog is gh's output without the marker this tool adds.
func signInLog(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" && l != "RUNNING" && !strings.HasPrefix(l, "talaria-signin-exit:") {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		return "gh said nothing"
	}
	return strings.Join(keep, " ")
}
