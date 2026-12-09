package browser

import (
	"encoding/json"
	"testing"

	"talaria/internal/tool"
)

// After a page is read, typing asks first: it is how a page's text, or a file's, gets into a form that sends it.
// Clicks and keys only send what was typed, so they are left alone.
func TestTypingCountsAsSendingOutButClickingDoesNot(t *testing.T) {
	reg := tool.NewRegistry()
	Register(reg, &Manager{}, "o")
	typ, _ := reg.Get("browser_type")
	if typ.Egress == nil || !typ.Egress(json.RawMessage(`{"ref":1,"text":"x"}`)) {
		t.Fatal("browser_type should ask after outside content")
	}
	for _, name := range []string{"browser_click", "browser_press", "browser_select", "browser_scroll"} {
		if tl, _ := reg.Get(name); tl.Egress != nil {
			t.Errorf("%s should not ask for this", name)
		}
	}
}
