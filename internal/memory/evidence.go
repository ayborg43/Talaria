package memory

import (
	"strings"
	"unicode"
)

// This file is the evidence rule. A note about a person goes into every later prompt, unattended jobs
// included, so it must rest on something the person said, not on something a web page, an email or a
// service said to the model. The rule is checked here, in code, not asked of the model: the model copies a
// phrase out of the person's own message, and the note is kept only if that phrase is really in one.

const (
	// maxQuote is the most of a message kept as the support for a note.
	maxQuote = 400
	// minQuote is the least a quote may be (unless it is the whole message): a word or two would match
	// almost anything the person ever wrote.
	minQuote = 8
)

// accents folds the letters people type with and without marks to the plain one, so a quote the model
// wrote "cafe" for a message that says "café" still counts. Quotation marks and dashes are made plain too.
var accents = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "ā", "a",
	"ç", "c", "ć", "c", "č", "c",
	"è", "e", "é", "e", "ê", "e", "ë", "e", "ē", "e", "ę", "e",
	"ì", "i", "í", "i", "î", "i", "ï", "i", "ī", "i",
	"ñ", "n", "ń", "n",
	"ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o", "ō", "o",
	"ù", "u", "ú", "u", "û", "u", "ü", "u", "ū", "u",
	"ý", "y", "ÿ", "y", "ś", "s", "š", "s", "ß", "ss", "ž", "z", "ź", "z", "ł", "l",
	"’", "'", "‘", "'", "‚", "'", "“", `"`, "”", `"`, "„", `"`, "«", `"`, "»", `"`, "‹", `"`, "›", `"`,
	"–", "-", "—", "-", "…", "...",
)

// Fold is text made comparable: lower case, no accents, curly quotes made straight, and every run of white
// space (line breaks included) a single space.
func Fold(s string) string {
	s = accents.Replace(strings.ToLower(s))
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// Quoted checks that quote is in something the person said and returns it tidied (one line, at most
// maxQuote characters) for the record. The comparison ignores case, accents, spacing, line breaks and the
// kind of quotation marks, and nothing else: a quote the model reworded, translated or corrected is not found.
func Quoted(quote string, said []string) (string, bool) {
	q := Fold(quote)
	if q == "" {
		return "", false
	}
	for _, m := range said {
		f := Fold(m)
		if strings.Contains(f, q) && (len([]rune(q)) >= minQuote || f == q) {
			return clip(oneLine(quote), maxQuote), true
		}
	}
	return "", false
}

// clip cuts s to at most n characters, on a character boundary.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
