package memory

import (
	"errors"
	"strings"
	"unicode"
)

const (
	// maxImportNote is the longest line taken as one note: a note is a short fact, and a paragraph pasted whole
	// would use up the room for many.
	maxImportNote = 300
	minImportNote = 4
	// maxImportLines bounds how much of a paste is read.
	maxImportLines = 400
)

// Imported says what became of a paste.
type Imported struct {
	Added     int
	Duplicate int // already in the notes
	TooLong   int // a line longer than a note may be
	NoRoom    int // the notes were full
	Skipped   int // blank, a heading, or too short to be a fact
	Unread    int // lines past the limit on how much of a paste is read
}

// Import takes notes the person pasted (a list from another assistant, a file of their own) and adds each line as a
// note in the target, written down as theirs: they put it there. Bullets and numbers are dropped, headings and
// blank lines skipped, and a line already in the notes is not added twice. It stops adding when the notes are full
// and says how many did not fit, so nothing is lost silently.
func (n *Notes) Import(t Target, text, source string) (Imported, error) {
	var res Imported
	if err := checkTarget(t); err != nil {
		return res, err
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > maxImportLines {
		res.Unread = len(lines) - maxImportLines
		lines = lines[:maxImportLines]
	}
	full := false
	for _, raw := range lines {
		line, ok := importLine(raw)
		if !ok {
			if strings.TrimSpace(raw) != "" {
				res.Skipped++
			}
			continue
		}
		if len([]rune(line)) > maxImportNote {
			res.TooLong++
			continue
		}
		entries, err := n.load(t)
		if err != nil {
			return res, err
		}
		if hasFold(entries, oneLine(line)) {
			res.Duplicate++
			continue
		}
		if full {
			res.NoRoom++
			continue
		}
		if err := n.add(t, line, source, handWritten); err != nil {
			if errors.Is(err, ErrFull) {
				full = true
				res.NoRoom++
				continue
			}
			return res, err
		}
		res.Added++
	}
	return res, nil
}

func hasFold(entries []Entry, text string) bool {
	for _, e := range entries {
		if strings.EqualFold(e.Text, text) {
			return true
		}
	}
	return false
}

// importLine tidies one pasted line into a note: no list marker, no quotation mark in front, no heading. ok is false
// for a line that is not a fact (blank, a heading, a lone label).
func importLine(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimLeft(s, ">")
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "---") || strings.HasPrefix(s, "```") {
		return "", false
	}
	// a bullet ("-", "*", "•", "–") or a number ("3." / "3)")
	switch r := []rune(s); {
	case len(r) > 1 && strings.ContainsRune("-*•–—", r[0]) && unicode.IsSpace(r[1]):
		s = strings.TrimSpace(string(r[1:]))
	default:
		i := 0
		for i < len(r) && unicode.IsDigit(r[i]) {
			i++
		}
		if i > 0 && i < len(r)-1 && (r[i] == '.' || r[i] == ')') && unicode.IsSpace(r[i+1]) {
			s = strings.TrimSpace(string(r[i+1:]))
		}
	}
	s = oneLine(s)
	if len([]rune(s)) < minImportNote || strings.HasSuffix(s, ":") {
		return "", false // too short to be a fact, or a label that introduces a list
	}
	return s, true
}
