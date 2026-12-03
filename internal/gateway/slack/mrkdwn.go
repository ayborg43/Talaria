package slack

import (
	"regexp"
	"strings"
)

// Slack's own markup is not Markdown: bold is *one star*, a link is <url|label>, and & < > are written as entities.
// The agent writes Markdown, so what it says is converted on the way out (and read back on the way in).

var (
	heading  = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*$`)
	bold     = regexp.MustCompile(`\*\*(.+?)\*\*|__(.+?)__`)
	mdLink   = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)
	bullet   = regexp.MustCompile(`^(\s*)[-*+]\s+`)
	slackURL = regexp.MustCompile(`<((?:https?|mailto):[^>|]+)(?:\|([^>]*))?>`)
	entities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
	escaper  = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
)

// Mrkdwn converts Markdown to Slack's markup. Code, fenced or inline, is shown as written.
func Mrkdwn(s string) string {
	lines := strings.Split(s, "\n")
	inFence := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			lines[i] = escaper.Replace(line)
			continue
		}
		if inFence {
			lines[i] = escaper.Replace(line)
			continue
		}
		// Inline code is the odd-numbered pieces between backticks: escaped, nothing else.
		parts := strings.Split(line, "`")
		for j := range parts {
			parts[j] = escaper.Replace(parts[j])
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
		p = bullet.ReplaceAllString(p, "${1}• ")
	}
	p = bold.ReplaceAllStringFunc(p, func(m string) string { return "*" + strings.Trim(m, "*_") + "*" })
	return mdLink.ReplaceAllString(p, "<$2|$1>")
}

// Plain reads what a person wrote in Slack as the plain text the agent should see: links as their address (with the
// label when there is one), and the entities undone.
func Plain(s string) string {
	s = slackURL.ReplaceAllStringFunc(s, func(m string) string {
		sub := slackURL.FindStringSubmatch(m)
		url, label := strings.TrimPrefix(sub[1], "mailto:"), sub[2]
		if label == "" || label == url {
			return url
		}
		return label + " (" + url + ")"
	})
	return entities.Replace(s)
}
