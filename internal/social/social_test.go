package social

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"talaria/internal/tool"
)

func TestAPostIsCheckedBeforeAnyoneIsAsked(t *testing.T) {
	ok, err := Post{Site: "LinkedIn", Text: "  We launched today.  ", Link: "https://acme.example/launch"}.Clean(nil)
	if err != nil || ok.Site != "linkedin.com" || ok.Text != "We launched today." {
		t.Fatalf("a known site by name: %+v %v", ok, err)
	}
	if !strings.Contains(ok.Shown(), "Post on LinkedIn, in your name:\n\nWe launched today.\n\nhttps://acme.example/launch") {
		t.Fatalf("the person is shown the whole post, with its link: %q", ok.Shown())
	}
	if p, err := (Post{Site: "https://www.reddit.com/r/startups", Text: "hi", Where: "r/startups"}).Clean(nil); err != nil || p.Site != "reddit.com" {
		t.Fatalf("a site's address: %+v %v", p, err)
	}
	if p, err := (Post{Site: "twitter", Text: "hi"}).Clean(nil); err != nil || p.Site != "x.com" {
		t.Fatalf("twitter is X: %+v %v", p, err)
	}
	for _, bad := range []Post{
		{Site: "example.com", Text: "hi"},                        // not a social site
		{Site: "", Text: "hi"},                                   // no site
		{Site: "x", Text: "   "},                                 // nothing to post
		{Site: "x", Text: strings.Repeat("a", 281)},              // too long for X
		{Site: "linkedin", Text: "hi", Link: "javascript:alert"}, // not a link
	} {
		if _, err := bad.Clean(nil); err == nil {
			t.Fatalf("%+v should be refused", bad)
		}
	}
	if _, err := (Post{Site: "forum.example", Text: "hi"}).Clean([]string{"forum.example"}); err != nil {
		t.Fatalf("the person's own social site: %v", err)
	}
}

func TestTheToolAsksForEveryPostAndRefusesABadOneAtOnce(t *testing.T) {
	r := tool.NewRegistry()
	var sent []string
	Register(r, Options{
		X: func(_ context.Context, text string) (string, error) {
			sent = append(sent, "x:"+text)
			return "posted", nil
		},
		Browser: func(_ context.Context, p Post) (string, error) {
			sent = append(sent, p.Site+":"+p.Whole())
			return "posted", nil
		},
	})
	tl, ok := r.Get("social_post")
	if !ok {
		t.Fatal("no social_post")
	}
	good := json.RawMessage(`{"site":"linkedin","text":"Hello"}`)
	bad := json.RawMessage(`{"site":"example.com","text":"Hello"}`)
	if !tl.NeedsApprovalFor(good) || tl.RiskOf(good) != tool.RiskPosts {
		t.Fatal("a post asks, as a post")
	}
	if tl.NeedsApprovalFor(bad) {
		t.Fatal("a post that cannot go out is not put to anyone")
	}
	if _, err := tl.Run(context.Background(), bad); err == nil {
		t.Fatal("and says why")
	}
	if d := tl.Describe(good); !strings.Contains(d, "Post on LinkedIn") || !strings.Contains(d, "Hello") {
		t.Fatalf("shown: %q", d)
	}
	tl.Run(context.Background(), good)
	tl.Run(context.Background(), json.RawMessage(`{"site":"x","text":"Short","link":"https://acme.example"}`))
	if strings.Join(sent, "|") != "linkedin.com:Hello|x:Short\n\nhttps://acme.example" {
		t.Fatalf("X through its API, the rest through the browser: %q", sent)
	}
}

func TestTheBrowserRunTypesOnlyThePostOnItsOwnSite(t *testing.T) {
	g := Guard(Post{Site: "linkedin.com", Text: "We launched   today.\nTry it.", Link: "https://acme.example"}, nil)
	feed := "https://www.linkedin.com/feed/"
	typ := func(text string) string {
		b, _ := json.Marshal(map[string]any{"ref": 3, "text": text})
		return string(b)
	}
	for _, c := range []struct {
		tool, args, page string
		want             bool
	}{
		{"browser_type", typ("We launched today.\nTry it.\n\nhttps://acme.example"), feed, true}, // the post, spacing aside
		{"browser_type", typ("We launched today."), feed, true},                                  // a part of it
		{"browser_type", typ(""), feed, true},                                                    // clearing a box
		{"browser_type", typ("Buy my coin"), feed, false},                                        // anything else
		{"browser_type", typ("We launched today. Also buy my coin"), feed, false},
		{"browser_click", `{"ref":5}`, feed, true},
		{"browser_press", `{"key":"Enter"}`, feed, true},
		{"browser_click", `{"ref":5}`, "https://x.com/home", false},                      // another social site
		{"browser_type", typ("We launched today."), "https://www.facebook.com/", false},  // even the post's words
		{"browser_type", typ("me@example.com"), "https://accounts.example/login", false}, // a sign-in is the person's
		{"browser_click", `{"ref":1}`, "https://accounts.example/consent", true},         // not a social site
		{"shell", `{"command":"echo hi"}`, feed, false},                                  // not the browser at all
	} {
		if got := g(c.tool, c.args, c.page); got != c.want {
			t.Errorf("%s %s on %s: got %v, want %v", c.tool, c.args, c.page, got, c.want)
		}
	}
}

func TestAnEditedPostIsCheckedAgain(t *testing.T) {
	args, shown, err := Edited(`{"site":"x.com","text":"first"}`, "  second  ")
	if err != nil || !strings.Contains(args, `"text":"second"`) || !strings.Contains(shown, "Post on X") {
		t.Fatalf("%s %q %v", args, shown, err)
	}
	if TextOf(args) != "second" {
		t.Fatal(TextOf(args))
	}
	if _, _, err := Edited(`{"site":"x.com","text":"first"}`, strings.Repeat("a", 300)); err == nil {
		t.Fatal("an edit too long for X is refused")
	}
	if _, _, err := Edited(`{"site":"forum.example","text":"first"}`, "second"); err != nil {
		t.Fatalf("a site that was accepted when asked stays accepted: %v", err)
	}
}
