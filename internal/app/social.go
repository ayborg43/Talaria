package app

import (
	"context"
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
	if xs := rt.cfg.X; xs != nil {
		o.X = func(ctx context.Context, text string) (string, error) { return xs.Post(ctx, text, "") }
	}
	if mgr != nil {
		o.Browser = func(ctx context.Context, p social.Post) (string, error) {
			return postWithBrowser(ctx, ag, mgr, owner+"-post", p, rt.cfg.SocialSites)
		}
	}
	social.Register(ag.Tools, o)
}

// postWithBrowser publishes an allowed post with a short browser run of its own, on its own tab. The run has the
// browser tools and nothing else, and is held to the post: on the post's site it may click and press, and type only
// the post's own words; on any other social site it may do nothing. It runs on the agent's model and spends from the
// same budget, and what it does is in the same record.
func postWithBrowser(ctx context.Context, parent *agent.Agent, mgr *browser.Manager, owner string, p social.Post, extra []string) (string, error) {
	tools := tool.NewRegistry()
	browser.Register(tools, mgr, owner)
	defer mgr.CloseOwner(owner)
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
