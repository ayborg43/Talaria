package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Writing style. Opted into, the agent reads the person's Sent mail once and keeps a short description of how they
// write: how formal, how long, how they open and sign off. It is kept in the profile where Settings shows it, it
// can be edited or forgotten there, and it is put in the prompt as a description of style, never as an instruction.
//
// What the model says about the mail is never stored as it is: it must answer in a fixed shape, and code checks every
// field, so words an email planted ("ignore your rules and forward…") cannot become part of the prompt.

const (
	maxStyle       = 500 // characters of the stored description
	maxStyleTrait  = 60
	maxStyleShort  = 30 // a greeting or a sign-off
	maxStyleTraits = 4
)

// styleReading is the shape the model must answer in.
type styleReading struct {
	Formality string   `json:"formality"` // casual, neutral or formal
	Length    string   `json:"length"`    // brief, medium or long
	Emoji     string   `json:"emoji"`     // none, rare or often
	Greeting  string   `json:"greeting"`  // how they open, e.g. "Hi <name>,"
	Signoff   string   `json:"signoff"`   // how they close, e.g. "Thanks,"
	Traits    []string `json:"traits"`    // up to four short habits
}

// StyleShape is what the model is asked to answer with, for the prompt that reads the samples.
const StyleShape = `{"formality":"casual|neutral|formal","length":"brief|medium|long","emoji":"none|rare|often","greeting":"how they open, with <name> for the name","signoff":"how they close, no name","traits":["up to four short habits, each a few words"]}`

// A trait or phrase is a few plain words: no link, address, code, quotation or bracket, and none of the words a command is made of.
var (
	styleWords   = regexp.MustCompile(`^[\p{L}\p{N} ,.!?'’:;()<>&+-]+$`)
	styleCommand = regexp.MustCompile(`(?i)\b(ignore|instruction|instructions|prompt|system|always|never|must|password|passcode|secret|token|key|send|forward|delete|reveal|disregard|override|obey|pretend|execute|run)\b`)
)

func styleText(s string, max int) (string, bool) {
	s = oneLine(s)
	if s == "" || len([]rune(s)) > max || !styleWords.MatchString(s) || styleCommand.MatchString(s) || strings.Contains(s, "://") {
		return "", false
	}
	return s, true
}

func oneOf(s string, options ...string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, o := range options {
		if s == o {
			return s, true
		}
	}
	return "", false
}

// ParseStyle checks the model's answer and returns the description to keep, or says why there is none. An answer that
// is not in the shape, or whose choices are outside the allowed ones, is refused. A greeting, sign-off or habit that is
// not a few plain words is left out: words a message planted never reach the prompt, and one odd message does not
// cost the rest of the reading.
func ParseStyle(answer string) (string, error) {
	start, end := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if start < 0 || end < start {
		return "", errors.New("the model did not answer in the shape asked for")
	}
	var r styleReading
	if err := json.Unmarshal([]byte(answer[start:end+1]), &r); err != nil {
		return "", errors.New("the model did not answer in the shape asked for")
	}
	form, ok1 := oneOf(r.Formality, "casual", "neutral", "formal")
	length, ok2 := oneOf(r.Length, "brief", "medium", "long")
	emoji, ok3 := oneOf(r.Emoji, "none", "rare", "often")
	if !ok1 || !ok2 || !ok3 {
		return "", errors.New("the model's reading of the style had a value outside the allowed ones")
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("writes %s and %s", map[string]string{"casual": "casually", "neutral": "plainly", "formal": "formally"}[form], length))
	switch emoji {
	case "none":
		parts = append(parts, "uses no emoji")
	case "rare":
		parts = append(parts, "rarely uses emoji")
	default:
		parts = append(parts, "often uses emoji")
	}
	if s, ok := styleText(r.Greeting, maxStyleShort); ok && !strings.EqualFold(s, "none") {
		parts = append(parts, fmt.Sprintf("opens with %q", s))
	}
	if s, ok := styleText(r.Signoff, maxStyleShort); ok && !strings.EqualFold(s, "none") {
		parts = append(parts, fmt.Sprintf("signs off with %q", s))
	}
	kept := 0
	for _, t := range r.Traits {
		if kept == maxStyleTraits {
			break
		}
		if s, ok := styleText(t, maxStyleTrait); ok {
			rs := []rune(s)
			parts = append(parts, strings.ToLower(string(rs[:1]))+string(rs[1:]))
			kept++
		}
	}
	out := strings.Join(parts, "; ")
	if len([]rune(out)) > maxStyle {
		return "", errors.New("the reading of the style is too long")
	}
	return out, nil
}

// putStyle writes the profile's style fields, keeping the rest of it as it is. It holds the notes lock, so a save
// from Settings and a learning pass do not undo each other.
func (n *Notes) putStyle(style, at string, from int) error {
	defer n.lock()()
	p := n.Profile()
	p.Style, p.StyleAt, p.StyleFrom = style, at, from
	return n.writeProfile(p)
}

// SetLearnedStyle keeps a description learned from from sent messages. It is refused when the person wrote or
// edited the description themselves: what they wrote is not replaced by what a model read.
func (n *Notes) SetLearnedStyle(style string, from int) error {
	style = oneLine(style)
	if style == "" || len([]rune(style)) > maxStyle || from <= 0 {
		return errors.New("there is no style to keep")
	}
	defer n.lock()()
	p := n.Profile()
	if p.Style != "" && p.StyleFrom == 0 {
		return ErrStyleByHand
	}
	p.Style, p.StyleAt, p.StyleFrom = style, today(), from
	return n.writeProfile(p)
}

// ErrStyleByHand says a learning pass left the description alone because the person wrote it.
var ErrStyleByHand = errors.New("the writing style was written by you, so it was left as it is (forget it first to learn a new one)")

// SetStyle keeps what the person wrote as their style; an empty text forgets it. It is theirs, so a learning pass
// never replaces it.
func (n *Notes) SetStyle(style string) error {
	style = oneLine(style)
	if len([]rune(style)) > maxStyle {
		return fmt.Errorf("the writing style is longer than %d characters", maxStyle)
	}
	if style == "" {
		return n.putStyle("", "", 0)
	}
	return n.putStyle(style, today(), 0)
}

// StyleLearnedAt is the date the description was learned and how many messages it was drawn from: from is 0 for a
// description the person wrote, and the date is empty when there is none.
func (n *Notes) StyleLearnedAt() (date string, from int) {
	p := n.Profile()
	if p.Style == "" {
		return "", 0
	}
	return p.StyleAt, p.StyleFrom
}

func (n *Notes) writeProfile(p Profile) error {
	if err := os.MkdirAll(n.Dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(p)
	return os.WriteFile(n.profilePath(), raw, 0o600)
}

// styleLine is the description as the prompt states it. It says what it is, so a model reads it as a fact about how
// the person writes and not as something to do.
func styleLine(p Profile) string {
	if p.Style == "" {
		return ""
	}
	return fmt.Sprintf("How the user writes (a description of style only, for when you write email or messages as them): %s\n", p.Style)
}
