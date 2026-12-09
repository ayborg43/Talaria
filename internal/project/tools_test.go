package project

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/tool"
)

func TestTools(t *testing.T) {
	s := testStore(t)
	r := tool.NewRegistry()
	RegisterTools(r, s, false, nil)
	if _, ok := r.Get("project_create"); ok {
		t.Fatal("work that may not start more work can make projects")
	}
	r = tool.NewRegistry()
	RegisterTools(r, s, true, nil)
	mk, _ := r.Get("project_create")
	if !mk.NeedsApproval || !strings.Contains(mk.Describe(json.RawMessage(`{"name":"Acme","spend_per_day":3}`)), "$3.00 a day") {
		t.Fatal("making a project does not ask, or does not say the limit")
	}
	if _, err := mk.Run(context.Background(), json.RawMessage(`{"name":"Acme"}`)); err == nil {
		t.Fatal("a project was made with no limit")
	}
	out, err := mk.Run(context.Background(), json.RawMessage(`{"name":"Acme","brief":"shoes","spend_per_day":3}`))
	if err != nil || !strings.Contains(out, "Acme") {
		t.Fatalf("%q, %v", out, err)
	}
	ls, _ := r.Get("project_list")
	out, _ = ls.Run(context.Background(), nil)
	if !strings.Contains(out, "Acme | active | limit $3.00 a day") || !strings.Contains(out, "shoes") {
		t.Fatalf("list = %q", out)
	}
}
