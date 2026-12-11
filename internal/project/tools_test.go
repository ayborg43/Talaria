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
	if !mk.NeedsApprovalFor(json.RawMessage(`{"name":"Acme","spend_per_day":3}`)) || !strings.Contains(mk.Describe(json.RawMessage(`{"name":"Acme","spend_per_day":3}`)), "$3.00 a day") {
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

func TestTheChatCanStartAProjectFromATemplate(t *testing.T) {
	s := testStore(t)
	st, _ := staffRig(t)
	r := tool.NewRegistry()
	RegisterTools(r, s, true, st)
	mk, _ := r.Get("project_create")
	tm, _ := TemplateOf("shop")
	for _, bad := range []string{
		`{"name":"Kicks","spend_per_day":3,"template":"shop"}`,
		`{"name":"Kicks","spend_per_day":3,"template":"shop","brief":` + mustJSON(tm.Brief) + `}`,
		`{"name":"Kicks","spend_per_day":3,"template":"nope","brief":"x"}`,
	} {
		if mk.NeedsApprovalFor(json.RawMessage(bad)) || mk.RiskOf(json.RawMessage(bad)) != 0 {
			t.Fatalf("the person is asked about a project that would be refused: %s", bad)
		}
		if _, err := mk.Run(context.Background(), json.RawMessage(bad)); err == nil {
			t.Fatalf("made from %s", bad)
		}
	}
	good := `{"name":"Kicks","spend_per_day":3,"template":"shop","brief":"We sell trainers to students in Lagos. No orders without my OK."}`
	if !mk.NeedsApprovalFor(json.RawMessage(good)) || mk.RiskOf(json.RawMessage(good)) != tool.RiskSpends || !strings.Contains(mk.Describe(json.RawMessage(good)), "(Online shop)") {
		t.Fatal("a good template project does not ask first, or does not say its kind")
	}
	out, err := mk.Run(context.Background(), json.RawMessage(good))
	if err != nil || !strings.Contains(out, "Ada (Shop manager)") || !strings.Contains(out, `template "shop"`) {
		t.Fatalf("%q %v", out, err)
	}
	if list, _ := s.List(); len(list) != 1 || len(st.Agents.Team(list[0].ID)) != 0 {
		t.Fatal("staff were hired without being asked")
	}

	hire, _ := r.Get("project_staff")
	if hire.Risk != tool.RiskSpends {
		t.Fatal("hiring staff, who spend every day, would not ask where only deleting and posting do")
	}
	args := json.RawMessage(`{"project":"Kicks","template":"shop"}`)
	if d := hire.Describe(args); !strings.Contains(d, "hire 3 staff for Kicks") || !strings.Contains(d, "Femi") {
		t.Fatal(d)
	}
	if _, err := hire.Run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if _, err := hire.Run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("the same template's staff were hired twice: %v", err)
	}
}

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }
