package skill

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"talaria/internal/tool"
)

func TestTheBundledGuidesAreWellFormed(t *testing.T) {
	guides := Bundled()
	if len(guides) < 12 {
		t.Fatalf("only %d guides", len(guides))
	}
	total := 0
	seen := map[string]bool{}
	for _, g := range guides {
		if seen[g.Name] {
			t.Errorf("%s twice", g.Name)
		}
		seen[g.Name] = true
		if !g.Bundled || !ValidName(g.Name) || g.Description == "" || len(g.Description) > 100 || len(g.Body) < 200 || len(g.Body) > 2500 {
			t.Errorf("%s: %+v (description %d, body %d)", g.Name, g.Bundled, len(g.Description), len(g.Body))
		}
		total += len(g.Description) + len(g.Name) + 4
		if strings.Contains(g.Body, "\n---\n") && strings.HasPrefix(g.Body, "name:") {
			t.Errorf("%s: frontmatter leaked into the body", g.Name)
		}
	}
	if total > 1800 {
		t.Errorf("the guides cost %d characters of every conversation's prompt: too many or too wordy", total)
	}
}

// A guide that names a tool that does not exist sends the model after it, so the names are checked against the tools
// Talaria really registers.
func TestTheGuidesOnlyNameToolsThatExist(t *testing.T) {
	name := regexp.MustCompile("`([a-z]+_[a-z_]+)`")
	for _, g := range Bundled() {
		for _, m := range name.FindAllStringSubmatch(g.Body, -1) {
			if !knownTools[m[1]] {
				t.Errorf("%s names `%s`, which is not a tool", g.Name, m[1])
			}
		}
	}
}

func TestASavedSkillReplacesABundledGuideAndDeletingItBringsTheGuideBack(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	g, err := s.Load("research-a-question")
	if err != nil || !g.Bundled || !strings.Contains(g.Body, "web_search") {
		t.Fatalf("%+v %v", g, err)
	}
	idx := s.Index()
	if strings.Count(idx, "research-a-question") != 1 || !strings.Contains(idx, "Available skills") {
		t.Fatalf("%s", idx)
	}
	if len(s.List()) != 0 {
		t.Fatal("a guide that comes with Talaria is not a saved skill")
	}

	if err := s.Delete("research-a-question"); err == nil || !strings.Contains(err.Error(), "comes with Talaria") {
		t.Fatalf("a bundled guide cannot be deleted: %v", err)
	}
	if err := s.Save("research-a-question", "My way", "Always ask me first."); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load("research-a-question"); got.Bundled || got.Body != "Always ask me first." {
		t.Fatalf("%+v", got)
	}
	idx = s.Index()
	if strings.Count(idx, "research-a-question") != 1 || !strings.Contains(idx, "research-a-question: My way") {
		t.Fatalf("the saved one replaces the bundled one in the list:\n%s", idx)
	}
	if err := s.Delete("research-a-question"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load("research-a-question"); !got.Bundled {
		t.Fatal("the bundled guide did not come back")
	}
}

func TestTheSkillToolsKnowTheBundledGuides(t *testing.T) {
	reg := tool.NewRegistry()
	RegisterTools(reg, &Store{Dir: t.TempDir()})
	call := func(name, args string) (string, error) {
		tl, _ := reg.Get(name)
		return tl.Run(context.Background(), json.RawMessage(args))
	}
	if out, err := call("skill_view", `{"name":"fix-a-failing-build"}`); err != nil || !strings.Contains(out, "Reproduce it first") {
		t.Fatalf("%q %v", out, err)
	}
	if out, _ := call("skill_list", `{}`); !strings.Contains(out, "triage-the-inbox") {
		t.Fatalf("%q", out)
	}
	if out, err := call("skill_save", `{"name":"triage-the-inbox","description":"mine","body":"x"}`); err != nil || !strings.Contains(out, "your own version of the bundled guide") {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := call("skill_delete", `{"name":"write-a-reply"}`); err == nil {
		t.Fatal("deleting a bundled guide")
	}
}
