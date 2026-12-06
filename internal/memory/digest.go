package memory

import (
	"fmt"
	"strings"
	"time"
)

// maxDigestChanges bounds how many recent changes the digest lists.
const maxDigestChanges = 15

// Digest is a short account of what the notes hold and what changed lately, for the person to read and correct: every
// note with how old it is and whether it rests on something they said, then the recent edits with their ids, so any
// can be undone. window is how far back the changes go.
func (n *Notes) Digest(now time.Time, window time.Duration) string {
	var b strings.Builder
	titles := map[Target]string{User: "What I know about you", Agent: "My own notes"}
	unconfirmed := 0
	for _, t := range []Target{User, Agent} {
		entries, used, limit, err := n.Entries(t)
		if err != nil {
			fmt.Fprintf(&b, "%s: could not be read (%v)\n\n", titles[t], err)
			continue
		}
		fmt.Fprintf(&b, "%s (%s, %d of %d characters):\n", titles[t], files[t], used, limit)
		if len(entries) == 0 {
			b.WriteString("  nothing yet\n")
		}
		for i, e := range entries {
			var notes []string
			if age := e.Age(); age != "" {
				notes = append(notes, "learned "+age)
			}
			if e.Unconfirmed {
				notes = append(notes, "unconfirmed: you never said this")
				if t == User {
					unconfirmed++
				}
			}
			line := fmt.Sprintf("  %d. %s", i+1, e.Text)
			if len(notes) > 0 {
				line += "  (" + strings.Join(notes, "; ") + ")"
			}
			b.WriteString(line + "\n")
		}
		b.WriteByte('\n')
	}
	if p := n.Profile(); p.Name != "" || p.Tone != "" {
		b.WriteString("You asked me to")
		if p.Name != "" {
			fmt.Fprintf(&b, " call you %s", p.Name)
		}
		if p.Tone != "" {
			if p.Name != "" {
				b.WriteString(" and to")
			}
			fmt.Fprintf(&b, " reply in this tone: %s", p.Tone)
		}
		b.WriteString(".\n\n")
	}
	if unconfirmed > 0 {
		fmt.Fprintf(&b, "%d of the notes about you rest on nothing you said. Tell me if they are wrong and I will correct them.\n\n", unconfirmed)
	}

	var recent []Change
	for _, c := range n.Changes(0) { // newest first
		if now.Sub(c.At) <= window {
			recent = append(recent, c)
		}
	}
	days := int(window.Hours() / 24)
	span := fmt.Sprintf("the last %d days", days)
	if days <= 1 {
		span = "the last day"
	}
	if len(recent) == 0 {
		fmt.Fprintf(&b, "Nothing changed in %s.\n", span)
		return b.String()
	}
	fmt.Fprintf(&b, "Changed in %s:\n", span)
	for i, c := range recent {
		if i == maxDigestChanges {
			fmt.Fprintf(&b, "  and %d more, older\n", len(recent)-i)
			break
		}
		b.WriteString("  " + changeLine(c, now) + "\n")
		if c.Quote != "" {
			fmt.Fprintf(&b, "      because you said: %q\n", short(c.Quote, 160))
		}
		if c.Why != "" {
			fmt.Fprintf(&b, "      why: %s\n", short(c.Why, 160))
		}
	}
	b.WriteString("\nPut one back the way it was with: memory undo ID\n")
	return b.String()
}

// changeLine is one recent edit in a line: its id, when, and what happened.
func changeLine(c Change, now time.Time) string {
	whose := "my notes"
	if Target(c.Target) == User {
		whose = "what I know about you"
	}
	var what string
	switch c.Action {
	case "add":
		what = fmt.Sprintf("added to %s: %q", whose, short(c.Text, 140))
	case "change", "supersede":
		what = fmt.Sprintf("changed in %s: %q became %q", whose, short(c.Before, 70), short(c.Text, 70))
	case "remove":
		what = fmt.Sprintf("removed from %s: %q", whose, short(c.Before, 140))
	case "archive":
		what = fmt.Sprintf("let go from %s: %q", whose, short(c.Before, 140))
	case "undo":
		what = fmt.Sprintf("put back in %s: %q", whose, short(firstNonEmpty(c.Text, c.Before), 140))
	default:
		what = fmt.Sprintf("%s in %s", c.Action, whose)
	}
	by := ""
	switch c.Source {
	case "you":
		by = ", by you"
	case "consolidation":
		by = ", while reviewing our conversations"
	}
	id := c.ID
	if id == "" {
		id = "-"
	}
	return fmt.Sprintf("[%s] %s: %s%s", id, agoShort(now.Sub(c.At)), what, by)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// agoShort says how long ago in a few words.
func agoShort(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// short cuts s to at most n characters and marks the cut.
func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
