package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Speaking is the other direction: a reply's text is turned into audio by an OpenAI-style /audio/speech endpoint
// (OpenAI itself, or a local server such as Kokoro-FastAPI that copies it). Like listening, nothing is kept: the text
// goes out for the one request, the audio comes back to the page, and neither is stored or logged.

// Speaking limits.
const (
	// MaxSpeakTotal is the most of one reply that is read aloud. A longer one is cut at a sentence, because audio is paid for by the character.
	MaxSpeakTotal = 6000
	// FirstChunk and LaterChunk are how long a spoken piece is, in characters. The first is short so sound begins
	// quickly; the rest are longer so the voice is not interrupted every few words.
	FirstChunk = 180
	LaterChunk = 450
	// MaxAudioBytes bounds what one piece of speech may weigh when it comes back.
	MaxAudioBytes = 16 << 20
)

// SpeakDefaults says where the usual speech service is, its model and voice, and the variable its key is usually in.
func SpeakDefaults() (baseURL, model, voice, keyEnv string) {
	return "https://api.openai.com/v1", "tts-1", "alloy", "OPENAI_API_KEY"
}

// Speaker is one text-to-speech service as the user set it up.
type Speaker struct {
	BaseURL string
	Model   string
	Voice   string
	Key     string
	HTTP    *http.Client
}

// ErrNothingToSay is returned when the text has no words left after the markup is taken out.
var ErrNothingToSay = errors.New("there is nothing to read aloud in that")

func (s *Speaker) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// Speak turns one piece of text into audio and says what kind it is (mp3). The text is read as it is: use Parts first.
func (s *Speaker) Speak(ctx context.Context, text string) ([]byte, string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, "", ErrNothingToSay
	}
	body, _ := json.Marshal(map[string]any{"model": s.Model, "input": text, "voice": s.Voice, "response_format": "mp3"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.BaseURL, "/")+"/audio/speech", bytes.NewReader(body))
	if err != nil {
		return nil, "", ErrDown
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/mpeg")
	if s.Key != "" {
		req.Header.Set("Authorization", "Bearer "+s.Key)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", ErrDown // the address and the key stay out of what is shown
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, MaxAudioBytes+1))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, "", ErrSpeakRefused
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, "", ErrSpeakBusy
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity:
		return nil, "", fmt.Errorf("the speech service did not accept that (%s): check the model and voice in Settings, Voice", firstLine(raw))
	case resp.StatusCode/100 != 2:
		return nil, "", fmt.Errorf("the speech service answered %d", resp.StatusCode)
	case len(raw) > MaxAudioBytes:
		return nil, "", fmt.Errorf("the speech came back larger than %d MB", MaxAudioBytes>>20)
	case len(raw) == 0:
		return nil, "", ErrDown
	}
	kind := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(kind, "audio/") {
		kind = "audio/mpeg"
	}
	return raw, kind, nil
}

// Errors for speaking; each message is safe to show.
var (
	ErrSpeakRefused = errors.New("the speech service refused the key: check it in Settings, Voice")
	ErrSpeakBusy    = errors.New("the speech service is busy or you have reached its limit: try again in a minute")
)

var (
	reFence       = regexp.MustCompile("(?s)```.*?(```|$)")
	reImage       = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	reLink        = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	reURL         = regexp.MustCompile(`https?://\S+`)
	reTag         = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	reHeading     = regexp.MustCompile(`^\s{0,3}#{1,6}\s+`)
	reBullet      = regexp.MustCompile(`^\s*([-*+]|\d{1,3}[.)])\s+`)
	reQuote       = regexp.MustCompile(`^\s*>+\s?`)
	reRule        = regexp.MustCompile(`^\s*([-*_]\s*){3,}$`)
	reTableSep    = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
	reEmphasis    = regexp.MustCompile(`(\*\*|__|~~|\*|_)`)
	reSentenceEnd = regexp.MustCompile(`[.!?…:;]["')\]]*$`)
	reSplit       = regexp.MustCompile(`([.!?…]["')\]]*)\s+`)
)

// Plain takes the markup out of a reply so it reads well aloud: code blocks are left out (and said so), links keep
// their words, headings and list items become sentences, and bare addresses become "a link".
func Plain(md string) string {
	md = reFence.ReplaceAllString(md, "\nThere is some code here, shown on screen.\n")
	var lines []string
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimRight(line, " \t\r")
		switch {
		case strings.TrimSpace(line) == "":
			lines = append(lines, "")
			continue
		case reRule.MatchString(line), reTableSep.MatchString(line) && strings.Contains(line, "-"):
			continue
		}
		heading := reHeading.MatchString(line)
		line = reHeading.ReplaceAllString(line, "")
		listed := reBullet.MatchString(line)
		line = reBullet.ReplaceAllString(line, "")
		line = reQuote.ReplaceAllString(line, "")
		if strings.HasPrefix(strings.TrimSpace(line), "|") { // a table row reads as a list of its cells
			cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			line = strings.Join(cells, ", ")
			listed = true
		}
		line = reImage.ReplaceAllString(line, "$1")
		line = reLink.ReplaceAllString(line, "$1")
		line = reURL.ReplaceAllString(line, "a link")
		line = reTag.ReplaceAllString(line, "")
		line = strings.ReplaceAll(line, "`", "")
		line = reEmphasis.ReplaceAllString(line, "")
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if (heading || listed) && !reSentenceEnd.MatchString(line) {
			line += "."
		}
		lines = append(lines, line)
	}
	// A blank line ends a paragraph; the lines inside one run together.
	var paras []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			paras = append(paras, strings.Join(cur, " "))
			cur = nil
		}
	}
	for _, l := range lines {
		if l == "" {
			flush()
			continue
		}
		cur = append(cur, l)
	}
	flush()
	return strings.Join(paras, "\n")
}

// Parts is a reply made ready to be spoken: the markup taken out, cut to MaxSpeakTotal at a sentence, and divided into
// pieces at sentence ends, a short first one and longer ones after. The same text always gives the same pieces, so a
// page can ask for them one at a time by number.
func Parts(md string) []string {
	text := Plain(md)
	if utf8.RuneCountInString(text) > MaxSpeakTotal {
		r := []rune(text)[:MaxSpeakTotal]
		cut := string(r)
		if i := strings.LastIndexAny(cut, ".!?\n"); i > MaxSpeakTotal/2 {
			cut = cut[:i+1]
		}
		text = cut
	}
	var sentences []string
	for _, para := range strings.Split(text, "\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		idx := reSplit.FindAllStringSubmatchIndex(para, -1)
		start := 0
		for _, m := range idx {
			sentences = append(sentences, strings.TrimSpace(para[start:m[3]]))
			start = m[1]
		}
		if tail := strings.TrimSpace(para[start:]); tail != "" {
			sentences = append(sentences, tail)
		}
		sentences = append(sentences, "\n") // the paragraph's end: a piece may end here but a sentence never spans it
	}
	var parts []string
	var cur strings.Builder
	limit := FirstChunk
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			parts = append(parts, s)
			limit = LaterChunk
		}
		cur.Reset()
	}
	for _, s := range sentences {
		if s == "\n" {
			if utf8.RuneCountInString(cur.String()) >= limit/2 {
				flush()
			}
			continue
		}
		for utf8.RuneCountInString(s) > limit { // one sentence longer than a piece: cut at a space
			cut := breakAt(s, limit)
			if cur.Len() > 0 {
				flush()
			}
			parts = append(parts, strings.TrimSpace(s[:cut]))
			limit = LaterChunk
			s = strings.TrimSpace(s[cut:])
		}
		if cur.Len() > 0 && utf8.RuneCountInString(cur.String())+1+utf8.RuneCountInString(s) > limit {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(s)
	}
	flush()
	return parts
}

// breakAt is where to cut a run of words that is too long for one piece: after the last comma or space before the limit.
func breakAt(s string, limit int) int {
	byteLimit := len(s)
	n := 0
	for i := range s {
		if n == limit {
			byteLimit = i
			break
		}
		n++
	}
	head := s[:byteLimit]
	if i := strings.LastIndexAny(head, ",;"); i > len(head)/2 {
		return i + 1
	}
	if i := strings.LastIndex(head, " "); i > len(head)/2 {
		return i
	}
	return byteLimit
}
