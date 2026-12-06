package memory

import (
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"talaria/internal/filelock"
)

// This file is the repair: the part of keeping the notes accurate that needs no model, no key and no money. It runs
// on its own every hour, and the review pass runs it first. It lets go of two kinds of note, and only these:
//
//   - a duplicate: a note that says the same thing as another once case, accents and punctuation are ignored. The
//     stronger one stays: a confirmed note over an unconfirmed one, then the newer.
//   - a stale guess: an unconfirmed note (the agent's own inference, resting on no quote from the person) that is
//     60 days old and was not said again since. Saying it again restarts its time (see add); replacing it with a
//     quoted version confirms it.
//
// Nothing is deleted outright. A note let go is recorded in the change list with the reason, and Undo puts it back.
// A note the person wrote, one with a quote, and one with no date are never let go for being old.

// staleAfter is how long an unconfirmed note may go unrepeated before it is let go.
const staleAfter = 60 * 24 * time.Hour

// Repaired says what a repair let go.
type Repaired struct {
	Duplicates int `json:"duplicates"`
	Stale      int `json:"stale"`
}

// Total is how many notes were let go.
func (r Repaired) Total() int { return r.Duplicates + r.Stale }

// lock serialises a change to the notes across everything that writes them: the agent, the person's edits in
// Settings, the review and the repair, in this process or another. It is best effort, as the file lock is: without
// it a change can be lost to another made at the same instant, as before. Use it as `defer n.lock()()`.
func (n *Notes) lock() func() {
	if n.Dir == "" {
		return func() {}
	}
	release, err := filelock.Lock(filepath.Join(n.Dir, "notes"))
	if err != nil {
		return func() {}
	}
	return release
}

// sameNote is what two notes must share to be duplicates: their words, with case, accents, punctuation and spacing
// ignored.
func sameNote(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return ' '
		}
		return r
	}, Fold(s))), " ")
}

// stronger says whether a is the one to keep over b: confirmed over unconfirmed, then the newer date (a note with
// no date is the oldest), and the later one in the file on a tie.
func stronger(a, b Entry) bool {
	if a.Unconfirmed != b.Unconfirmed {
		return !a.Unconfirmed
	}
	return a.Date >= b.Date
}

// Repair lets go of duplicates and stale guesses, in both files, and says how many. now is the time to judge
// age by.
func (n *Notes) Repair(now time.Time) (Repaired, error) {
	var out Repaired
	defer n.lock()()
	for _, t := range []Target{Agent, User} {
		entries, err := n.load(t)
		if err != nil {
			return out, err
		}
		type gone struct {
			e   Entry
			why string
		}
		var let []gone
		drop := make([]bool, len(entries))

		best := map[string]int{} // the strongest entry seen for each wording
		for i, e := range entries {
			k := sameNote(e.Text)
			j, seen := best[k]
			switch {
			case !seen:
				best[k] = i
			case stronger(e, entries[j]):
				drop[j] = true
				best[k] = i
				let = append(let, gone{entries[j], "a duplicate of a note that was kept"})
				out.Duplicates++
			default:
				drop[i] = true
				let = append(let, gone{e, "a duplicate of a note that was kept"})
				out.Duplicates++
			}
		}
		for i, e := range entries {
			if drop[i] || !e.Unconfirmed || e.Date == "" {
				continue
			}
			d, err := time.ParseInLocation("2006-01-02", e.Date, time.Local)
			if err != nil || now.Sub(d) < staleAfter {
				continue
			}
			drop[i] = true
			let = append(let, gone{e, "a guess the person never confirmed, not repeated for 60 days"})
			out.Stale++
		}
		if len(let) == 0 {
			continue
		}
		kept := make([]Entry, 0, len(entries))
		for i, e := range entries {
			if !drop[i] {
				kept = append(kept, e)
			}
		}
		if err := n.save(t, kept); err != nil {
			return Repaired{}, err
		}
		for _, g := range let {
			if n.Log != nil {
				n.Log.Record(Change{At: now, Target: string(t), Action: "archive", Before: g.e.Text, Source: "repair", Why: g.why})
			}
		}
	}
	return out, nil
}
