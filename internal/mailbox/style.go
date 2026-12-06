package mailbox

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Writing samples: what the person wrote in their own Sent folder, cleaned so that
// only their own wording is left. Nothing here is stored; the caller shows the samples
// to a model once and keeps a short description of the style.

const (
	sampleFetchLen  = 32 << 10 // how much of one sent message is read: a long message is cut, not skipped
	sampleBatch     = 20       // messages asked for in one command
	sampleMaxChars  = 700      // how much of one cleaned message is kept
	sampleMinChars  = 40       // a shorter one ("ok, thanks") says nothing about style
	sampleDefaultN  = 30
	sampleLookAhead = 3 // how many times the wanted number of messages are looked at, since many are filtered out
)

// sentNames are the names a Sent folder usually has when the server does not mark it.
var sentNames = []string{"sent", "sent items", "sent mail", "sent messages", "[gmail]/sent mail", "[google mail]/sent mail", "inbox.sent"}

// sentFolder finds the Sent folder among a LIST: the one the server marks \Sent, else one with a usual name.
func sentFolder(entries []listEntry) string {
	byName := ""
	for _, e := range entries {
		name, err := decodeFolder(e.name)
		if err != nil {
			name = e.name
		}
		skip := false
		for _, a := range e.attrs {
			switch a {
			case `\noselect`, `\nonexistent`:
				skip = true
			case `\sent`:
				if !skip {
					return name
				}
			}
		}
		if skip {
			continue
		}
		if byName == "" && slices.Contains(sentNames, strings.ToLower(name)) {
			byName = name
		}
	}
	return byName
}

// SentSamples reads up to max of the person's recent sent messages from the last days days (0 is any), cleaned,
// newest first. A message that is mostly someone else's words (a forward, a long quote), an automatic reply, or too
// short to show a style is left out. It reads the folder without changing it.
func (s *Service) SentSamples(ctx context.Context, max, days int) ([]string, error) {
	if max <= 0 {
		max = sampleDefaultN
	}
	var out []string
	err := s.session(ctx, func(c *client) error {
		res, err := c.run("LIST", str(""), str("*"))
		if err != nil {
			return err
		}
		folder := sentFolder(res.list)
		if folder == "" {
			return fmt.Errorf("no Sent folder was found (the folders are listed by `tal email folders`)")
		}
		if err := s.examine(c, folder); err != nil {
			return err
		}
		args := []arg{raw("ALL")}
		if days > 0 {
			now := s.now().In(s.zone())
			start := now.AddDate(0, 0, -(days - 1))
			args = []arg{raw("SINCE " + imapDate(start))}
		}
		sr, err := c.run("UID SEARCH", args...)
		if err != nil {
			return err
		}
		uids := sr.nums
		slices.SortFunc(uids, func(a, b uint32) int { return cmp.Compare(b, a) }) // newest first
		if limit := max * sampleLookAhead; len(uids) > limit {
			uids = uids[:limit]
		}
		for len(uids) > 0 && len(out) < max {
			n := min(sampleBatch, len(uids))
			batch := slices.Clone(uids[:n])
			uids = uids[n:]
			slices.Sort(batch)
			fr, err := c.run("UID FETCH", raw(uidList(batch)),
				raw(fmt.Sprintf("(UID RFC822.SIZE BODY.PEEK[]<0.%d>)", sampleFetchLen)))
			if err != nil {
				return err
			}
			got := map[uint32]string{}
			for _, f := range fr.fetches {
				m, perr := parseMessage([]byte(str1(f["BODY"])), int(num(f["RFC822.SIZE"])) > sampleFetchLen)
				if perr != nil || automaticReply(m.Subject) {
					continue
				}
				if text := CleanSent(m.Body); text != "" {
					got[num(f["UID"])] = text
				}
			}
			for i := len(batch) - 1; i >= 0 && len(out) < max; i-- { // newest of the batch first
				if t, ok := got[batch[i]]; ok {
					out = append(out, t)
				}
			}
		}
		return nil
	})
	return out, err
}

var autoSubject = regexp.MustCompile(`(?i)^\s*(automatic reply|auto(matic)?[- ]?reply|out of (the )?office|autoreply)\b`)

func automaticReply(subject string) bool { return autoSubject.MatchString(subject) }

var (
	quoteIntro  = regexp.MustCompile(`(?i)^(on .{5,120} wrote:?|le .{5,120} a écrit\s*:?|-{2,}\s*(original message|forwarded message|reply message)\s*-{2,}|_{5,}|from:\s.+|sent from my .+|get outlook for .+)$`)
	urlRe       = regexp.MustCompile(`(?i)\b(https?://|www\.)\S+`)
	emailRe     = regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	numberRe    = regexp.MustCompile(`\d[\d\s().-]{2,}\d`)
	greetingRe  = regexp.MustCompile(`(?i)^(hi|hello|hey|dear|good (morning|afternoon|evening))\b[ ,]*([\p{L}'’-]+)?`)
	greetingEnd = regexp.MustCompile(`(?i)^(hi|hello|hey|dear)$`)
)

// CleanSent reduces a sent message to what the person wrote in it: it stops at the first quoted reply, forward
// or signature, drops quoted lines, and replaces links, addresses and numbers (which are about someone else
// or could be an account or a phone number) with a placeholder, and the name in a greeting too. It returns ""
// when too little of the person's own writing is left.
func CleanSent(body string) string {
	var keep []string
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, ">"):
			continue
		case t == "--" || t == "-- " || strings.TrimRight(line, " ") == "--":
			// the signature starts here
			return finishSample(keep)
		case quoteIntro.MatchString(t):
			return finishSample(keep)
		}
		keep = append(keep, t)
	}
	return finishSample(keep)
}

func finishSample(lines []string) string {
	// Blank lines are kept as one, so the paragraphs of a message show.
	var b strings.Builder
	blank := true
	for _, l := range lines {
		if l == "" {
			if !blank {
				b.WriteString("\n")
			}
			blank = true
			continue
		}
		b.WriteString(l + "\n")
		blank = false
	}
	text := strings.TrimSpace(b.String())
	text = urlRe.ReplaceAllString(text, "<link>")
	text = emailRe.ReplaceAllString(text, "<email>")
	text = numberRe.ReplaceAllString(text, "<number>")
	text = maskGreeting(text)
	if letters(text) < sampleMinChars {
		return ""
	}
	if r := []rune(text); len(r) > sampleMaxChars {
		text = strings.TrimSpace(string(r[:sampleMaxChars])) + "…"
	}
	return text
}

// maskGreeting replaces the name after "Hi" with <name>: how they greet shows, who they greet does not.
func maskGreeting(text string) string {
	first, rest, _ := strings.Cut(text, "\n")
	m := greetingRe.FindStringSubmatchIndex(first)
	if m == nil || m[6] < 0 {
		return text
	}
	name := first[m[6]:m[7]]
	if greetingEnd.MatchString(strings.TrimSpace(name)) || strings.EqualFold(name, "there") || strings.EqualFold(name, "all") || strings.EqualFold(name, "team") {
		return text
	}
	first = first[:m[6]] + "<name>" + first[m[7]:]
	if rest == "" {
		return first
	}
	return first + "\n" + rest
}

// letters counts the letters in text: a message of numbers and symbols has no style to learn.
func letters(text string) int {
	n := 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}
