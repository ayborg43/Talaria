package mcp

import (
	"strings"
	"testing"
)

func TestEveryPresetIsASafeServerEntry(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Presets() {
		if seen[p.Name] {
			t.Errorf("%s is listed twice", p.Name)
		}
		seen[p.Name] = true
		srv := p.Server()
		if err := srv.Validate(p.Name); err != nil {
			t.Errorf("%s: %v", p.Name, err)
		}
		if !strings.HasPrefix(p.URL, "https://") || srv.OAuth == nil || len(srv.Headers) > 0 {
			t.Errorf("%s must sign in with OAuth over https, with no fixed token: %+v", p.Name, srv)
		}
		if srv.Permissions != PermReads {
			t.Errorf("%s: only reads may run unasked, got %q", p.Name, srv.Permissions)
		}
		if p.Label == "" || p.Note == "" {
			t.Errorf("%s needs a label and a note", p.Name)
		}
		if got, ok := PresetFor(p.Name); !ok || got.URL != p.URL {
			t.Errorf("PresetFor(%q) = %+v, %v", p.Name, got, ok)
		}
	}
	for _, want := range []string{"notion", "linear"} {
		if !seen[want] {
			t.Errorf("no %s preset", want)
		}
	}
	if _, ok := PresetFor("nope"); ok {
		t.Error("an unknown name is not a preset")
	}
}

func TestSetPresetsIsUndone(t *testing.T) {
	restore := SetPresets([]Preset{{Name: "x", URL: "https://x.example/mcp"}})
	if _, ok := PresetFor("x"); !ok {
		t.Fatal("replaced")
	}
	restore()
	if _, ok := PresetFor("x"); ok {
		t.Fatal("not restored")
	}
}
