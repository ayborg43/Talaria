package social

import (
	"context"
	"encoding/json"
	"errors"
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
		X: func(_ context.Context, text string, _ *Picture) (string, error) {
			sent = append(sent, "x:"+text)
			return "posted", nil
		},
		Browser: func(_ context.Context, p Post, _ *Picture) (string, error) {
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

func TestAPostCarriesAKeptPictureAndShowsItsName(t *testing.T) {
	r := tool.NewRegistry()
	var got *Picture
	Register(r, Options{
		Browser: func(_ context.Context, p Post, pic *Picture) (string, error) { got = pic; return "posted", nil },
		Picture: func(id string) (Picture, error) {
			switch id {
			case "img1":
				return Picture{Name: "launch.png", MIME: "image/png", Data: []byte("png")}, nil
			case "doc1":
				return Picture{Name: "plan.pdf", MIME: "application/pdf", Data: []byte("%PDF")}, nil
			}
			return Picture{}, errors.New("no such file")
		},
	})
	tl, _ := r.Get("social_post")
	good := json.RawMessage(`{"site":"linkedin","text":"We launched","image":"img1"}`)
	if d := tl.Describe(good); !strings.Contains(d, "With the picture: launch.png") {
		t.Fatalf("the person sees which picture: %q", d)
	}
	for _, bad := range []string{`{"site":"linkedin","text":"x","image":"doc1"}`, `{"site":"linkedin","text":"x","image":"nope"}`} {
		if tl.NeedsApprovalFor(json.RawMessage(bad)) {
			t.Fatalf("%s is refused at once", bad)
		}
	}
	if _, err := tl.Run(context.Background(), good); err != nil || got == nil || got.Name != "launch.png" {
		t.Fatalf("the picture goes with it: %v %+v", err, got)
	}
	if !strings.Contains(Task(Post{Site: "linkedin.com", Text: "x", Image: "img1"}), AttachTool) {
		t.Fatal("the browser run is told to attach it")
	}
	// Where no files are kept, a post with a picture is refused rather than posted without it.
	r2 := tool.NewRegistry()
	Register(r2, Options{Browser: func(context.Context, Post, *Picture) (string, error) { return "", nil }})
	tl2, _ := r2.Get("social_post")
	if tl2.NeedsApprovalFor(good) {
		t.Fatal("a picture that cannot be found is not silently dropped")
	}
	if args, _, err := Edited(string(good), "We launched today"); err != nil || PictureOf(args) != "img1" {
		t.Fatalf("an edit keeps the picture: %v %s", err, args)
	}
}
