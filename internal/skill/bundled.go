package skill

import (
	"embed"
	"slices"
	"strings"
	"sync"
)

// The guides that come with Talaria: short procedures for common jobs, written against the tools it really has. They
// are text inside the binary (about 12 KB), read once when first asked for, and they are never written to disk, so
// there is nothing to keep up to date. A skill the person saves under the same name replaces the bundled one, and
// removing theirs brings it back.
//
//go:embed guides/*.md
var guideFiles embed.FS

var (
	guidesOnce sync.Once
	guides     []Skill
)

// Bundled lists the guides that come with Talaria, sorted by name.
func Bundled() []Skill {
	guidesOnce.Do(func() {
		entries, err := guideFiles.ReadDir("guides")
		if err != nil {
			return
		}
		for _, e := range entries {
			raw, err := guideFiles.ReadFile("guides/" + e.Name())
			if err != nil {
				continue
			}
			sk := parse(string(raw))
			sk.Name = strings.TrimSuffix(e.Name(), ".md")
			sk.Bundled = true
			if ValidName(sk.Name) && sk.Description != "" && sk.Body != "" {
				guides = append(guides, sk)
			}
		}
		slices.SortFunc(guides, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	})
	return guides
}

// bundledNamed finds a bundled guide by name.
func bundledNamed(name string) (Skill, bool) {
	for _, g := range Bundled() {
		if g.Name == name {
			return g, true
		}
	}
	return Skill{}, false
}
