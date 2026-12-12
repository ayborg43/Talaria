package phone

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/tool"
)

func TestPhoneRunAsksAndCarriesTheCommandAsItIs(t *testing.T) {
	h := fast()
	var got string
	f := &fakePhone{answer: func(op string, args json.RawMessage) (any, string) {
		got = op + " " + string(args)
		return map[string]any{"stdout": "Linux localhost\n", "exit_code": 0}, ""
	}}
	linked(t, h, f, OpCommand)
	r := tool.NewRegistry()
	RegisterTools(r, h)
	tl, ok := r.Get("phone_run")
	if !ok || !tl.NeedsApproval || tl.Egress == nil || !tl.Untrusted {
		t.Fatalf("phone_run must ask every time and mark its output: %+v", tl)
	}
	args := json.RawMessage(`{"command":"uname -a; echo 'hi there'"}`)
	if d := tl.Describe(args); !strings.Contains(d, "uname -a; echo 'hi there'") {
		t.Fatalf("the person is not shown the command: %q", d)
	}
	if tl.RiskOf(json.RawMessage(`{"command":"rm -rf ~/notes"}`))&tool.RiskDeletes == 0 {
		t.Fatal("a deleting command is not marked as one")
	}
	out, err := tl.Run(context.Background(), args)
	if err != nil || !strings.Contains(out, "Linux localhost") || !strings.Contains(out, "exit code: 0") {
		t.Fatalf("got %q, %v", out, err)
	}
	if got != `command {"command":"uname -a; echo 'hi there'"}` {
		t.Fatalf("sent %s", got)
	}
}

func TestPhoneRunRefusesHiddenCharactersAndASwitchedOffPhone(t *testing.T) {
	if _, err := parseRun(json.RawMessage("{\"command\":\"ls‮\"}")); err == nil {
		t.Fatal("an invisible character got through")
	}
	h := fast()
	linked(t, h, &fakePhone{}, OpStatus)
	r := tool.NewRegistry()
	RegisterTools(r, h)
	tl, _ := r.Get("phone_run")
	if _, err := tl.Run(context.Background(), json.RawMessage(`{"command":"ls"}`)); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("got %v", err)
	}
}
