package project

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/tool"
)

// Talaria can show what waits on a project, and allow or refuse it when the person says which; the call is put to
// the person with each request written out.
func TestRequestsCanBeListedAndAnsweredFromAChat(t *testing.T) {
	s := testStore(t)
	p, err := s.Add(Project{Name: "Chopdesk", SpendPerDay: 2})
	if err != nil {
		t.Fatal(err)
	}
	mail, _, _ := s.Ask(Action{Project: p.ID, Agent: "a1", Who: "Femi", Tool: "send_mail", Args: `{"to":"x"}`, Shown: "Send a mail to x", Why: "to reach the first restaurant"})
	post, _, _ := s.Ask(Action{Project: p.ID, Agent: "a2", Who: "Ifeoma", Tool: "social_post", Args: `{"text":"hi"}`, Shown: "Post hi"})
	kicked := 0
	r := tool.NewRegistry()
	RegisterTools(r, s, true, &Staffing{Kick: func() { kicked++ }})
	list, _ := r.Get("project_requests")
	out, err := list.Run(context.Background(), json.RawMessage(`{}`))
	if err != nil || !strings.Contains(out, "Chopdesk") || !strings.Contains(out, "2 waiting") || !strings.Contains(out, "Femi") ||
		!strings.Contains(out, "to reach the first restaurant") || !strings.Contains(out, "/#projects/"+p.ID) {
		t.Fatalf("%v\n%s", err, out)
	}
	ans, ok := r.Get("project_request_answer")
	if !ok || !ans.NeedsApproval {
		t.Fatal("answering requests must be put to the person")
	}
	if err := ans.Check(json.RawMessage(`{"project":"chopdesk","ids":[999],"allow":true}`)); err == nil {
		t.Fatal("a request that does not wait was taken")
	}
	allow := json.RawMessage(`{"project":"Chopdesk","ids":[` + itoa(mail.ID) + `],"allow":true}`)
	if d := ans.Describe(allow); !strings.Contains(d, "Allow 1 request") || !strings.Contains(d, "Send a mail to x") {
		t.Fatalf("the person is not shown what is allowed: %s", d)
	}
	if out, err := ans.Run(context.Background(), allow); err != nil || !strings.Contains(out, "allowed") || kicked != 1 {
		t.Fatalf("%v %s kicked %d", err, out, kicked)
	}
	if out, err := ans.Run(context.Background(), json.RawMessage(`{"project":"Chopdesk","all":true,"allow":false,"why":"not yet"}`)); err != nil || !strings.Contains(out, "refused") {
		t.Fatalf("%v %s", err, out)
	}
	if a, _ := s.ActionOf(p.ID, mail.ID); a.Status != ActionAllowed {
		t.Fatalf("mail is %s", a.Status)
	}
	if a, _ := s.ActionOf(p.ID, post.ID); a.Status != ActionRefused {
		t.Fatalf("post is %s", a.Status)
	}
	if out, _ := list.Run(context.Background(), json.RawMessage(`{"project":"Chopdesk"}`)); out != "nothing waits for the user's approval" {
		t.Fatal(out)
	}
	// A project's own staff and jobs may read the list but not answer it.
	r = tool.NewRegistry()
	RegisterTools(r, s, false, nil)
	if _, ok := r.Get("project_request_answer"); ok {
		t.Fatal("staff could answer their own requests")
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
