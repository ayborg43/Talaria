package provider

import (
	"context"
	"strings"
	"testing"
)

func TestPhoneMessagesTakeTurns(t *testing.T) {
	got := PhoneMessages([]Message{
		{Role: RoleSystem, Content: "Be kind."},
		{Role: RoleUser, Content: "Find my notes"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{Name: "docs_search"}}},
		{Role: RoleTool, Content: "two notes"},
		{Role: RoleUser, Content: "and?", Images: []Image{{MIME: "image/png"}}},
	})
	roles := []string{}
	for _, m := range got {
		roles = append(roles, m.Role)
	}
	if strings.Join(roles, ",") != "system,user,assistant,user" {
		t.Fatalf("roles %v", roles)
	}
	if !strings.Contains(got[0].Content, "Be kind.") || !strings.Contains(got[0].Content, "cannot use tools") {
		t.Fatalf("system %q", got[0].Content)
	}
	if !strings.Contains(got[3].Content, "two notes") || !strings.Contains(got[3].Content, NoImageNote) {
		t.Fatalf("last %q", got[3].Content)
	}
}

func TestAPhoneProfileWithoutAPhoneSaysSo(t *testing.T) {
	SetPhone(nil)
	p, err := New(Spec{Type: TypePhone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != ErrNoPhone {
		t.Fatalf("got %v", err)
	}
	SetPhone(func(_ context.Context, msgs []PhoneMsg, max int, on func(string)) (PhoneReply, error) {
		return PhoneReply{Text: " ok ", TokensIn: 3, TokensOut: 1}, nil
	})
	defer SetPhone(nil)
	m, err := p.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}, Tools: []ToolSpec{{Name: "x"}}})
	if err != nil || m.Content != "ok" || len(m.ToolCalls) != 0 || m.Usage.In != 3 {
		t.Fatalf("got %+v, %v", m, err)
	}
}
