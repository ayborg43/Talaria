package skill

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// knownTools is every tool name registered anywhere in the program, read from the source (a tool is registered with
// `Name: "..."`), so a guide cannot name a tool that was renamed or never existed.
var knownTools = func() map[string]bool {
	known := map[string]bool{}
	name := regexp.MustCompile(`Name:\s+"([a-z][a-z_]*)"`)
	filepath.WalkDir("..", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, m := range name.FindAllStringSubmatch(string(raw), -1) {
			known[m[1]] = true
		}
		return nil
	})
	return known
}()

func TestTheListOfKnownToolsIsRead(t *testing.T) {
	for _, n := range []string{"shell", "web_search", "email_draft", "watch_create"} {
		if !knownTools[n] {
			t.Fatalf("%s is a tool, and was not found in the source: the check below would pass for the wrong reason", n)
		}
	}
	if knownTools["no_such_tool"] {
		t.Fatal("found a tool that does not exist")
	}
}
