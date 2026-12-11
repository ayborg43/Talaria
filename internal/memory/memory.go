// Package memory holds Talaria's small, always-in-prompt notes (MEMORY.md and
// USER.md) and the searchable session history.
package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Target selects which note file an operation applies to.
type Target string

const (
	Agent Target = "memory" // MEMORY.md: the agent's own notes
	User  Target = "user"   // USER.md: what the agent knows about the user
)

// Entry is one note. Date is the day it was written ("2006-01-02"), empty for
// a note added by hand or migrated from an older file that carried no dates.
// Source is where it came from when that is known: the session that wrote it,
// or "you" for a hand edit. Both let a later pass drop a stale or superseded
// note in favour of a newer one, and let the person see what changed and undo it.
type Entry struct {
	Date   string
	Source string
	Text   string
	// Unconfirmed marks a note that rests on no quote from the person (the agent's own inference), so the
	// prompt says it is likely rather than certain. A note with a quote, or one the person wrote, is confirmed.
	Unconfirmed bool
}

// Line renders the entry as it is kept in the file: the date, then the source
// in a "^"-marked word, then the note. A note written by hand may have neither.
func (e Entry) Line() string {
	text := strings.TrimPrefix(oneLine(e.Text), unconfirmedMark)
	if e.Unconfirmed {
		text = unconfirmedMark + text
	}
	src := sourceWord(e.Source)
	switch {
	case e.Date != "" && src != "":
		return e.Date + " ^" + src + " " + text
	case e.Date != "":
		return e.Date + " " + text
	case src != "":
		return "^" + src + " " + text
	}
	return text
}

// unconfirmedMark leads the text of a note that rests on no quote, in the file.
const unconfirmedMark = "~ "

// Age says how old the note is in words a person reads at a glance ("3 weeks
// ago"), and "" when it carries no date.
func (e Entry) Age() string { return ageWords(e.Date) }

// caps keep the prompt small; the agent must consolidate to stay under them.
var caps = map[Target]int{Agent: 2200, User: 1375}

var files = map[Target]string{Agent: "MEMORY.md", User: "USER.md"}

// Notes persists entries for both targets under Dir. Changes are recorded in
// Log (if set) so the user can see, and undo, what the agent recently learned.
type Notes struct {
	Dir string
	Log *Log
}

func (n *Notes) logPath(t Target) string { return filepath.Join(n.Dir, files[t]) }

// today is the date stamped onto a note, in the server's own time zone.
func today() string { return time.Now().Format("2006-01-02") }

// oneLine collapses an entry to a single line: the files hold one note per
// line, so a date prefix can sit in front of it without ambiguity.
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "§", "")
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// sourceWord makes a session id or "you" safe to sit in a line: one word, no
// control characters, and short enough not to crowd the note it marks.
func sourceWord(s string) string {
	s = strings.Join(strings.Fields(s), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func checkTarget(t Target) error {
	if _, ok := caps[t]; !ok {
		return fmt.Errorf("unknown target %q: use %q or %q", t, Agent, User)
	}
	return nil
}

// ageWords turns a stored date into how long ago it was, in the largest unit
// that still reads as a date: "today", "yesterday", "3 weeks ago".
func ageWords(date string) string {
	if date == "" {
		return ""
	}
	d, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return ""
	}
	days := int(time.Since(d).Hours() / 24)
	switch {
	case days <= 0:
		return "today"
	case days == 1:
		return "yesterday"
	case days < 14:
		return fmt.Sprintf("%d days ago", days)
	case days < 60:
		return fmt.Sprintf("%d weeks ago", days/7)
	case days < 730:
		return fmt.Sprintf("%d months ago", days/30)
	default:
		return fmt.Sprintf("%d years ago", days/365)
	}
}

// parseLine reads one line of the current format: an optional leading date, an
// optional "^source" word, then the note itself. A line with neither is a
// hand-written note.
func parseLine(line string) Entry {
	e := parseBase(line)
	if rest, ok := strings.CutPrefix(e.Text, unconfirmedMark); ok {
		e.Unconfirmed, e.Text = true, strings.TrimSpace(rest)
	}
	return e
}

func parseBase(line string) Entry {
	line = strings.TrimSpace(line)
	if len(line) >= 11 && line[4] == '-' && line[7] == '-' && line[10] == ' ' {
		if _, err := time.Parse("2006-01-02", line[:10]); err == nil {
			e := Entry{Date: line[:10]}
			line = strings.TrimSpace(line[10:])
			if strings.HasPrefix(line, "^") {
				src, rest, _ := strings.Cut(line, " ")
				e.Source, line = strings.TrimPrefix(src, "^"), strings.TrimSpace(rest)
			}
			e.Text = line
			return e
		}
	}
	if strings.HasPrefix(line, "^") {
		src, rest, _ := strings.Cut(line, " ")
		return Entry{Source: strings.TrimPrefix(src, "^"), Text: strings.TrimSpace(rest)}
	}
	return Entry{Text: line}
}

// load reads the entries of one target. Files from before the dates existed
// (notes separated by "§", possibly over several lines) are read as one note
// each, with no date.
func (n *Notes) load(t Target) ([]Entry, error) {
	raw, err := os.ReadFile(n.logPath(t))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	s := string(raw)
	var out []Entry
	if strings.Contains(s, "§") { // the old format
		for _, chunk := range strings.Split(s, "§") {
			if text := oneLine(chunk); text != "" {
				out = append(out, Entry{Text: text})
			}
		}
		return out, nil
	}
	for _, line := range strings.Split(s, "\n") {
		if e := parseLine(line); e.Text != "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// ErrFull is what a write that would not fit under a file's size limit matches (see errors.Is).
var ErrFull = errors.New("the notes are full")

type fullError struct{ msg string }

func (e fullError) Error() string        { return e.msg }
func (e fullError) Is(target error) bool { return target == ErrFull }

// save writes the entries, one per line, dated and sourced where that is known.
func (n *Notes) save(t Target, entries []Entry) error {
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, e.Line())
	}
	text := strings.Join(lines, "\n")
	if len(text) > caps[t] {
		return fullError{fmt.Sprintf("%s would be %d characters, over the %d limit: replace or remove entries to make room",
			files[t], len(text), caps[t])}
	}
	if err := os.MkdirAll(n.Dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(n.logPath(t), []byte(text), 0o600)
}

func (n *Notes) record(t Target, action, before, text, source, quote string) {
	if n.Log == nil {
		return
	}
	n.Log.Record(Change{At: time.Now(), Target: string(t), Action: action, Before: before, Text: text, Source: source, Quote: quote})
}

// evidence is what a note rests on. A quote is a phrase checked to be in the person's own words (kept in the
// record of changes, not in the capped file). A note the person wrote, or one with a quote, is confirmed;
// any other is saved but marked unconfirmed.
type evidence struct {
	quote     string
	confirmed bool
}

// handWritten is the evidence of an edit the person made, or that predates the rule: confirmed, no quote.
var handWritten = evidence{confirmed: true}

func (ev evidence) unconfirmed() bool { return !ev.confirmed }
func (ev evidence) shown() string     { return ev.quote }

// Similar lists the notes that look like they are about the same thing as text without being the same: most of the
// shorter one's words appear in the other ("Lives in Lagos" and "Lives in Abuja"). It is only a hint, for telling a
// writer that a new note may be correcting an old one, and it never changes anything.
func (n *Notes) Similar(t Target, text string) []Entry {
	entries, err := n.load(t)
	if err != nil {
		return nil
	}
	want := words(text)
	if len(want) < 2 {
		return nil
	}
	var out []Entry
	for _, e := range entries {
		if strings.EqualFold(oneLine(e.Text), oneLine(text)) {
			continue
		}
		have := words(e.Text)
		if len(have) < 2 {
			continue
		}
		shared := 0
		for w := range want {
			if have[w] {
				shared++
			}
		}
		if float64(shared)/float64(min(len(want), len(have))) >= 0.5 {
			out = append(out, e)
		}
	}
	return out
}

// words is the set of lower-case words of two letters or more in s.
func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(Fold(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) >= 2 {
			out[w] = true
		}
	}
	return out
}

// Add appends a dated note; an exact duplicate is a no-op.
func (n *Notes) Add(t Target, text, source string) error { return n.add(t, text, source, handWritten) }

func (n *Notes) add(t Target, text, source string, ev evidence, drop ...string) error {
	if err := checkTarget(t); err != nil {
		return err
	}
	text = oneLine(text)
	if text == "" {
		return errors.New("content is empty")
	}
	defer n.lock()()
	entries, err := n.load(t)
	if err != nil {
		return err
	}
	kept, dropped, err := without(entries, drop, -1)
	if err != nil {
		return err
	}
	if len(dropped) > 0 { // making room: the new note goes in with the stale ones out, in one write
		for _, e := range kept {
			if strings.EqualFold(e.Text, text) {
				return errors.New("that note is already stored: leave drop out")
			}
		}
		if err := n.save(t, append(kept, Entry{Date: today(), Source: source, Text: text, Unconfirmed: ev.unconfirmed()})); err != nil {
			return err
		}
		for _, d := range dropped {
			n.record(t, "remove", d, "", source, "")
		}
		n.record(t, "add", "", text, source, ev.shown())
		return nil
	}
	for i, e := range entries {
		if strings.EqualFold(e.Text, text) {
			// Said again, so it is not forgotten: an unconfirmed note that is repeated starts its time over.
			if e.Unconfirmed && e.Date != "" && e.Date != today() {
				entries[i].Date = today()
				return n.save(t, entries)
			}
			return nil
		}
	}
	if err := n.save(t, append(entries, Entry{Date: today(), Source: source, Text: text, Unconfirmed: ev.unconfirmed()})); err != nil {
		return err
	}
	n.record(t, "add", "", text, source, ev.shown())
	return nil
}

// without is entries less the one each drop snippet picks out, and the texts taken out. keep is an index that must
// not be dropped (the entry being rewritten), or -1.
func without(entries []Entry, drop []string, keep int) ([]Entry, []string, error) {
	if len(drop) == 0 {
		return entries, nil, nil
	}
	gone := map[int]bool{}
	for _, d := range drop {
		i, err := find(entries, d)
		if err != nil {
			return nil, nil, fmt.Errorf("drop: %w", err)
		}
		if i == keep {
			return nil, nil, fmt.Errorf("drop: %q is the note being changed", d)
		}
		gone[i] = true
	}
	var kept []Entry
	var texts []string
	for i, e := range entries {
		if gone[i] {
			texts = append(texts, e.Text)
		} else {
			kept = append(kept, e)
		}
	}
	return kept, texts, nil
}

// find returns the index of the single entry whose text contains substr.
func find(entries []Entry, substr string) (int, error) {
	if strings.TrimSpace(substr) == "" {
		return 0, errors.New("old text is empty")
	}
	idx := -1
	for i, e := range entries {
		if strings.Contains(e.Text, substr) {
			if idx >= 0 {
				return 0, fmt.Errorf("%q matches more than one entry; use a longer snippet", substr)
			}
			idx = i
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("no entry contains %q", substr)
	}
	return idx, nil
}

// Replace swaps the one entry containing old for text, and restamps it today.
func (n *Notes) Replace(t Target, old, text, source string) error {
	return n.rewrite(t, old, text, source, "change", handWritten)
}

// Supersede is a Replace that says the older note is no longer true, rather
// than merely corrected: consolidation uses it when a later conversation
// contradicts an earlier one. The trail keeps what it said, so it can be undone.
func (n *Notes) Supersede(t Target, old, text, source string) error {
	return n.rewrite(t, old, text, source, "supersede", handWritten)
}

func (n *Notes) rewrite(t Target, old, text, source, action string, ev evidence, drop ...string) error {
	if err := checkTarget(t); err != nil {
		return err
	}
	text = oneLine(text)
	if text == "" {
		return errors.New("content is empty")
	}
	defer n.lock()()
	entries, err := n.load(t)
	if err != nil {
		return err
	}
	i, err := find(entries, old)
	if err != nil {
		return err
	}
	before := entries[i].Text
	entries[i] = Entry{Date: today(), Source: source, Text: text, Unconfirmed: ev.unconfirmed()}
	kept, dropped, err := without(entries, drop, i)
	if err != nil {
		return err
	}
	if err := n.save(t, kept); err != nil {
		return err
	}
	for _, d := range dropped {
		n.record(t, "remove", d, "", source, "")
	}
	n.record(t, action, before, text, source, ev.shown())
	return nil
}

// Remove deletes the one entry containing old.
func (n *Notes) Remove(t Target, old, source string) error {
	if err := checkTarget(t); err != nil {
		return err
	}
	defer n.lock()()
	entries, err := n.load(t)
	if err != nil {
		return err
	}
	i, err := find(entries, old)
	if err != nil {
		return err
	}
	before := entries[i].Text
	if err := n.save(t, append(entries[:i], entries[i+1:]...)); err != nil {
		return err
	}
	n.record(t, "remove", before, "", source, "")
	return nil
}

// Usage describes how full a target is, for the model to manage space.
func (n *Notes) Usage(t Target) string {
	entries, _ := n.load(t)
	used := 0
	for _, e := range entries {
		used += len(e.Line()) + 1
	}
	return fmt.Sprintf("%d/%d chars", used, caps[t])
}

// Prompt renders both files for the system prompt. It is read once at session
// start, so edits made during a session show up in the next one. Each note says
// how long ago it was learned, so a newer note visibly outranks an older one.
func (n *Notes) Prompt() string {
	var b strings.Builder
	b.WriteString(n.profilePrompt())
	for _, t := range []Target{Agent, User} {
		entries, _ := n.load(t)
		title := map[Target]string{Agent: "Your notes (MEMORY.md)", User: "About the user (USER.md)"}[t]
		fmt.Fprintf(&b, "%s [%s]:\n", title, n.Usage(t))
		if len(entries) == 0 {
			b.WriteString("(empty)\n")
		}
		for _, e := range entries {
			var notes []string
			if age := e.Age(); age != "" {
				notes = append(notes, "learned "+age)
			}
			if e.Unconfirmed {
				notes = append(notes, "unconfirmed: the person never said this, treat it as likely, not certain")
			}
			if len(notes) > 0 {
				fmt.Fprintf(&b, "- %s (%s)\n", e.Text, strings.Join(notes, "; "))
			} else {
				fmt.Fprintf(&b, "- %s\n", e.Text)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// Changes lists the most recent note edits, newest first, for the "recently
// learned" list the person reviews and undoes from.
func (n *Notes) Changes(limit int) []Change { return n.Log.Recent(limit) }

// Undo puts one recorded change back the way it was, and records the undo so
// the trail still shows both. It refuses when the note has moved on since: an
// undo aimed at one edit must never land on another.
func (n *Notes) Undo(id string) error {
	if n.Log == nil {
		return errors.New("there is no record of changes here")
	}
	c, ok := n.Log.Find(id)
	if !ok {
		return errors.New("that change is no longer in the record")
	}
	if err := checkTarget(Target(c.Target)); err != nil {
		return err
	}
	t := Target(c.Target)
	switch c.Action {
	case "add":
		if err := n.Remove(t, c.Text, "you"); err != nil {
			return err
		}
	case "change", "supersede":
		defer n.lock()()
		entries, err := n.load(t)
		if err != nil {
			return err
		}
		i := exact(entries, c.Text)
		if i < 0 {
			return errors.New("the note has changed since, so there is nothing to put back")
		}
		entries[i] = Entry{Date: today(), Source: "you", Text: c.Before}
		if err := n.save(t, entries); err != nil {
			return err
		}
		n.record(t, "undo", c.Text, c.Before, "you", "")
	case "remove", "archive": // an archived note comes back the way a removed one does
		defer n.lock()()
		entries, err := n.load(t)
		if err != nil {
			return err
		}
		if exact(entries, c.Before) >= 0 {
			return errors.New("the note is already back")
		}
		if err := n.save(t, append(entries, Entry{Date: today(), Source: "you", Text: c.Before})); err != nil {
			return err
		}
		n.record(t, "undo", "", c.Before, "you", "")
	default:
		return errors.New("that change cannot be undone")
	}
	return nil
}

// exact returns the index of the entry whose text is exactly s, or -1.
func exact(entries []Entry, s string) int {
	for i, e := range entries {
		if e.Text == strings.TrimSpace(s) {
			return i
		}
	}
	return -1
}
