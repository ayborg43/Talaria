package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"talaria/internal/memory"
)

const memoryUsage = "usage: memory [days]  (what I know about you and what changed, 1 to 90 days; the default is 7)  |  memory undo ID"

const memoryImportUsage = "usage: tal memory import [-agent] [FILE]  (a list of notes from FILE, or from standard input when piped: one note per line; they go in what I know about you, or with -agent in my own notes)"

// maxImportBytes is the most a paste may be.
const maxImportBytes = 256 << 10

// memoryCommand is `tal memory` and the chat command /memory: what the notes hold, what changed lately, and a way to
// put one change back. It never edits a note except by undoing a recorded change.
func memoryCommand(n *memory.Notes, args []string, now time.Time) string {
	days := 7
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "import":
			return "Importing needs the pasted text: run `tal memory import FILE` (or pipe it in) where Talaria runs. " + memoryImportUsage
		case "undo":
			if len(args) != 2 {
				return memoryUsage
			}
			if err := n.Undo(args[1]); err != nil {
				return "Not undone: " + err.Error()
			}
			return "Put back the way it was. `memory` shows the notes as they are now."
		}
		d, err := strconv.Atoi(args[0])
		if err != nil || d < 1 || d > 90 || len(args) > 1 {
			return memoryUsage
		}
		days = d
	}
	return strings.TrimRight(n.Digest(now, time.Duration(days)*24*time.Hour), "\n")
}

// openNotes opens the notes kept under home, the way the running app does.
func openNotes(home string) *memory.Notes {
	return &memory.Notes{Dir: filepath.Join(home, "memories"), Log: memory.OpenLog(filepath.Join(home, "memories", "changes.jsonl"))}
}

func (c *cli) runMemoryCmd(args []string) error {
	if len(args) > 0 && args[0] == "eval" { // needs a model, so it sets one up
		if err := c.setupModel(false); err != nil {
			return err
		}
		defer c.closeModel()
		return c.runMemoryEval(args[1:], os.Stdout)
	}
	if len(args) > 0 && args[0] == "import" {
		var in io.Reader = os.Stdin
		if isTerminal(os.Stdin) {
			in = nil
		}
		return runMemoryImport(openNotes(c.home), args[1:], in, os.Stdout)
	}
	fmt.Println(memoryCommand(openNotes(c.home), args, time.Now()))
	return nil
}

// runMemoryImport is `tal memory import`: notes the person pasted are added as theirs. stdin is nil when nothing is
// piped in, so a bare command does not sit waiting for a keyboard.
func runMemoryImport(n *memory.Notes, args []string, stdin io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("memory import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	agentNotes := fs.Bool("agent", false, "import into the agent's own notes")
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		return errors.New(memoryImportUsage)
	}
	var src io.Reader
	switch {
	case fs.NArg() == 1 && fs.Arg(0) != "-":
		f, err := os.Open(fs.Arg(0))
		if err != nil {
			return err
		}
		defer f.Close()
		src = f
	case stdin != nil:
		src = stdin
	default:
		return errors.New(memoryImportUsage)
	}
	raw, err := io.ReadAll(io.LimitReader(src, maxImportBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxImportBytes {
		return fmt.Errorf("that is more than %d KB: import it in parts", maxImportBytes>>10)
	}
	target, where := memory.User, "what I know about you (USER.md)"
	if *agentNotes {
		target, where = memory.Agent, "my own notes (MEMORY.md)"
	}
	res, err := n.Import(target, string(raw), "import")
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Added %d to %s.\n", res.Added, where)
	for _, p := range []struct {
		n    int
		what string
	}{
		{res.Duplicate, "already there"},
		{res.TooLong, "too long to be a note (over 300 characters): shorten and import again"},
		{res.NoRoom, "did not fit, because the notes are full: remove or shorten some, then import again"},
		{res.Skipped, "skipped: headings, labels or too short to be a fact"},
		{res.Unread, "not read, past the first 400 lines"},
	} {
		if p.n > 0 {
			fmt.Fprintf(out, "  %d %s\n", p.n, p.what)
		}
	}
	if res.Added > 0 {
		fmt.Fprintln(out, "`tal memory` shows them, and `tal memory undo ID` takes one back out.")
	}
	return nil
}
