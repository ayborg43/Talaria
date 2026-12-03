package whatsapp

import (
	"regexp"
	"strings"
)

// WhatsApp's markup is a small cousin of Markdown: *bold*, _italic_, ~strike~ and ``` fences. The agent writes Markdown,
// so what it says is converted on the way out. WhatsApp shows no links as labels, so a link keeps its address.

var (
	heading = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*$`)
	bold    = regexp.MustCompile(`\*\*(.+?)\*\*|__(.+?)__`)
	mdLink  = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)
)

// Format converts Markdown to WhatsApp's markup. Code, fenced or inline, is left as written.
func Format(s string) string {
	lines := strings.Split(s, "\n")
	inFence := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		parts := strings.Split(line, "`")
		for j := range parts {
			if j%2 == 1 && j < len(parts)-1 { // between two backticks: code
				continue
			}
			parts[j] = convertProse(parts[j], j == 0)
		}
		lines[i] = strings.Join(parts, "`")
	}
	return strings.Join(lines, "\n")
}

func convertProse(p string, lineStart bool) string {
	if lineStart {
		if m := heading.FindStringSubmatch(p); m != nil {
			return "*" + strings.Trim(m[1], "*") + "*"
		}
	}
	p = bold.ReplaceAllStringFunc(p, func(m string) string { return "*" + strings.Trim(m, "*_") + "*" })
	return mdLink.ReplaceAllString(p, "$1 ($2)")
}
