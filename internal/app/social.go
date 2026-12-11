package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"talaria/internal/agent"
	"talaria/internal/browser"
	"talaria/internal/social"
	"talaria/internal/tool"
)

// postTimeout bounds one browser run that publishes an allowed post.
const postTimeout = 8 * time.Minute

// offerSocial gives the agent social_post: on X through its API when a token is set, and on any social site through
// the browser of env, when there is one.
func (rt *Runtime) offerSocial(ag *agent.Agent, mgr *browser.Manager, owner string) {
	o := social.Options{Extra: rt.cfg.SocialSites}
	if st := rt.cfg.Files; st != nil {
		o.Picture = func(id string) (social.Picture, error) {
			f, data, err := st.Open(id)
			if err != nil {
				return social.Picture{}, err
			}
			return social.Picture{Name: f.Name, MIME: f.MIME, Data: data}, nil
		}
	}
	if xs := rt.cfg.X; xs != nil {
		o.X = func(ctx context.Context, text string, pic *social.Picture) (string, error) {
			if pic == nil {
				return xs.Post(ctx, text, "")
			}
			return xs.PostWith(ctx, text, "", pic.Name, pic.MIME, pic.Data)
		}
	}
	if mgr != nil {
		o.Browser = func(ctx context.Context, p social.Post, pic *social.Picture) (string, error) {
			return postWithBrowser(ctx, ag, mgr, owner+"-post", p, pic, rt.cfg.SocialSites)
		}
	}
	social.Register(ag.Tools, o)
}

// postWithBrowser publishes an allowed post with a short browser run of its own, on its own tab. The run has the
// browser tools and nothing else, and is held to the post: on the post's site it may click and press, and type only
// the post's own words; on any other social site it may do nothing. It runs on the agent's model and spends from the
// same budget, and what it does is in the same record.
func postWithBrowser(ctx context.Context, parent *agent.Agent, mgr *browser.Manager, owner string, p social.Post, pic *social.Picture, extra []string) (string, error) {
	tools := tool.NewRegistry()
	browser.Register(tools, mgr, owner)
	defer mgr.CloseOwner(owner)
	if pic != nil {
		registerAttach(tools, p.Site, *pic, func() *browser.Page { return mgr.Peek(owner) })
	}
	page := func() string {
		if pg := mgr.Peek(owner); pg != nil {
			_, url, _ := pg.Element(0)
			return url
		}
		return ""
	}
	return runPost(ctx, postAgent(parent, tools, page, p, extra), parent, p)
}

// postAgent is the browser run for one allowed post. page says which page its next call acts on.
func postAgent(parent *agent.Agent, tools *tool.Registry, page func() string, p social.Post, extra []string) *agent.Agent {
	guard := social.Guard(p, extra)
	// The approval is asked about what the call will do in words; the guard needs the call itself, which the agent
	// offers to Defer first. Defer rules and says it keeps nothing, and Approve gives the ruling: calls run one at a time.
	var mu sync.Mutex
	ruling := false
	return &agent.Agent{
		Provider:    parent.Provider,
		Model:       parent.Model,
		Tools:       tools,
		System:      social.System,
		MaxSteps:    40,
		Gate:        postGate{parent.Gate},
		BeforeModel: parent.BeforeModel,
		Label:       "post on " + social.Name(p.Site),
		Defer: func(_ context.Context, r agent.Request) (string, bool) {
			mu.Lock()
			ruling = guard(r.Tool, r.Args, page())
			mu.Unlock()
			return "", false
		},
		Approve: func(string, string) bool {
			mu.Lock()
			defer mu.Unlock()
			ok := ruling
			ruling = false
			return ok
		},
		OnToolStart: parent.OnToolStart,
	}
}

func runPost(ctx context.Context, run, parent *agent.Agent, p social.Post) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	out, err := run.Run(runCtx, social.Task(p))
	if run.Acted() {
		parent.MarkActed()
	}
	site := social.Name(p.Site)
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("it took longer than %s", postTimeout)
		}
		return "", tool.Uncertain(fmt.Errorf("posting on %s did not finish, so it may or may not be up: look on %s before trying again (%v)", site, site, err))
	}
	out = strings.TrimSpace(out)
	if strings.Contains(out, social.SignInNeeded) {
		return "", fmt.Errorf("not posted: %s is not signed in in Talaria's browser. The person signs in once, in their own chat "+
			"(ask Talaria to open %s and tap Open browser on the card), and then the post can be asked for again", site, p.Site)
	}
	if out == "" {
		out = "the browser run finished without saying where"
	}
	return "Posted on " + site + ". " + out, nil
}

// postGate keeps the parent's record and its refusals, and puts every call that acts on a page to the guard: no rule
// and no earlier "always allow" lets one through unchecked.
type postGate struct{ parent tool.Gate }

func (g postGate) Verdict(name string, needsApproval bool) tool.Verdict {
	v := tool.Verdict{Via: "auto"}
	if g.parent != nil {
		v = g.parent.Verdict(name, needsApproval)
	}
	if v.Action == tool.Deny || v.Action == tool.Handoff {
		return tool.Verdict{Action: tool.Deny, Via: v.Via, Rule: v.Rule} // nobody is there to hand it to
	}
	if needsApproval {
		return tool.Verdict{Action: tool.Ask, Via: "allowed post"}
	}
	if v.Action != tool.Allow { // nothing else is put to anyone: there is nobody to ask
		return tool.Verdict{Action: tool.Allow, Via: "allowed post"}
	}
	return v
}

func (g postGate) Scrub(text string) string {
	if g.parent == nil {
		return text
	}
	return g.parent.Scrub(text)
}

func (g postGate) Record(e tool.Entry) {
	if g.parent != nil {
		g.parent.Record(e)
	}
}

// registerAttach gives a post's browser run the one way it has to add a file: the post's own picture, and only on the
// post's own site. It cannot name another file.
func registerAttach(tools *tool.Registry, site string, pic social.Picture, page func() *browser.Page) {
	tools.Register(tool.Tool{
		Name:        social.AttachTool,
		Description: "Attach the post's picture (" + pic.Name + ") to the post being written. ref: the photo or media button, or the file input; leave it out to use the page's own file input.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"ref":{"type":"integer","description":"the photo or media button or file input, from the snapshot"}}}`),
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Ref int `json:"ref"`
			}
			json.Unmarshal(raw, &a)
			pg := page()
			if pg == nil {
				return "", errors.New("no page is open: open the site and its post box first")
			}
			if err := pg.AttachFile(ctx, a.Ref, pic.Name, pic.MIME, pic.Data, site); err != nil {
				return "", err
			}
			return "Attached " + pic.Name + ". Take a snapshot to check it shows in the post before publishing.", nil
		},
	})
}
