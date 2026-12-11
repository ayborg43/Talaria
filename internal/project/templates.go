package project

import (
	"regexp"
	"slices"
	"strings"

	"talaria/internal/persona"
)

// Template is a quick start for a kind of project: a brief to fill in and a staff to hire. Nothing in it is saved
// until the person makes the project and hires the staff, each of which they can change first.
type Template struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	About string `json:"about"`
	// Brief has blanks in square brackets for the person to fill in.
	Brief string `json:"brief"`
	Staff []Hire `json:"staff"`
}

// Templates are the kinds of project there is a quick start for.
var Templates = []Template{
	{
		ID: "saas", Name: "SaaS startup", About: "A software product sold by subscription: research, building, launch and first customers.",
		Brief: "We are building [the product, in one line] for [who it is for].\n" +
			"Goal for the next three months: [for example, 20 paying customers].\n" +
			"Our edge: [why someone picks us].\n" +
			"Off-limits: no spending money, no messages to customers or the public without my OK, no changes to live systems.",
		Staff: []Hire{
			{Role: "Product lead", Name: "Nora", Weight: Demanding, Instructions: "Keep the product focused on the goal: turn what customers and the team learn into a short, ordered list of what to build next, with the reason for each. Write specs a builder can follow."},
			{Role: "Engineer", Name: "Kai", Weight: Demanding, Scopes: []string{"files", "shell", "git", "web"}, Instructions: "Build and fix what the plan asks for, in the project's folder. For the product's code, clone its repository with git_clone, change files with git_write, commit each piece of work on a branch of its own with git_commit, and propose it with git_pr for review; never work on main. Keep changes small, test them, and say plainly what works and what does not."},
			{Role: "Market researcher", Name: "Ravi", Weight: Routine, Scopes: []string{"web"}, Instructions: "Find and compare competitors, prices and where our customers talk. Give sources for every claim and keep findings in the project notes."},
			{Role: "Growth marketer", Name: "Mia", Weight: Routine, Scopes: []string{"web", "files", "social"}, Instructions: "Draft launch posts, landing page copy and outreach lists. Propose each social media post with social_post, written in full for its site: it waits for the person's OK on the project's page, and goes out exactly as they allow it. Keep longer drafts and the posting plan in the project's folder."},
		},
	},
	{
		ID: "content", Name: "Content business", About: "A newsletter, blog or channel: ideas, writing, editing and growing an audience.",
		Brief: "We publish [what: a newsletter, blog, channel] about [the topic] for [the readers].\n" +
			"Voice: [for example, plain, practical, a little dry].\n" +
			"Schedule: [for example, one piece a week, on Tuesday].\n" +
			"Off-limits: nothing is published or sent without my OK; no claims without a source.",
		Staff: []Hire{
			{Role: "Editor", Name: "Iris", Weight: Demanding, Instructions: "Plan the schedule, choose the ideas worth doing, and edit drafts until they are clear, accurate and in the house voice. Keep a style guide in the project notes."},
			{Role: "Researcher", Name: "Theo", Weight: Routine, Scopes: []string{"web"}, Instructions: "Find what readers are asking about and the facts a piece needs, with sources. Suggest ideas with a one-line reason each."},
			{Role: "Writer", Name: "Lena", Weight: Routine, Scopes: []string{"files", "web"}, Instructions: "Write drafts from the editor's outline into the project's folder, in the house voice, with sources noted."},
		},
	},
	{
		ID: "shop", Name: "Online shop", About: "Selling physical products online: suppliers, listings, marketing and customer questions.",
		Brief: "We sell [the products] to [the customers] through [the shop: a site, a marketplace].\n" +
			"Goal: [for example, 50 orders a month by the end of the quarter].\n" +
			"Margins and limits: [for example, keep prices under a figure, ship within the country only].\n" +
			"Off-limits: no orders, payments or messages to suppliers or customers without my OK.",
		Staff: []Hire{
			{Role: "Shop manager", Name: "Ada", Weight: Demanding, Instructions: "Keep the shop moving toward the goal: decide what to stock, price and promote, and keep the team's work in order."},
			{Role: "Sourcing researcher", Name: "Femi", Weight: Routine, Scopes: []string{"web"}, Instructions: "Find and compare suppliers, costs and delivery times, with sources. Never contact a supplier: draft what to send instead."},
			{Role: "Listings writer", Name: "Zara", Weight: Routine, Scopes: []string{"files", "web"}, Instructions: "Write product titles, descriptions and photos briefs that sell honestly, into the project's folder."},
		},
	},
	{
		ID: "services", Name: "Services agency", About: "Selling a service to businesses: finding leads, proposals and delivering the work.",
		Brief: "We offer [the service] to [the kind of business].\n" +
			"Goal: [for example, three new clients this quarter].\n" +
			"Pricing: [how we charge].\n" +
			"Off-limits: no messages to prospects or clients without my OK; no promises on price or dates without me.",
		Staff: []Hire{
			{Role: "Account lead", Name: "Sam", Weight: Demanding, Instructions: "Turn leads into proposals and keep each client's work on track: what was promised, what is due, what is late."},
			{Role: "Lead researcher", Name: "Bea", Weight: Routine, Scopes: []string{"web"}, Instructions: "Find businesses that fit, with why each fits and a public way to reach them. Keep the list in the project's folder."},
			{Role: "Proposal writer", Name: "Leo", Weight: Routine, Scopes: []string{"files"}, Instructions: "Draft proposals, case studies and follow-ups from the account lead's notes, into the project's folder."},
		},
	},
}

// TemplateOf is a template by its ID or name.
func TemplateOf(ref string) (Template, bool) {
	ref = strings.TrimSpace(ref)
	for _, t := range Templates {
		if strings.EqualFold(t.ID, ref) || strings.EqualFold(t.Name, ref) {
			return t, true
		}
	}
	return Template{}, false
}

var blank = regexp.MustCompile(`\[[^\]]+\]`)

// Blanks are the parts of the template's brief still in brief, to be filled in.
func (t Template) Blanks(brief string) []string {
	var out []string
	for _, b := range blank.FindAllString(t.Brief, -1) {
		if strings.Contains(brief, b) && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// StaffFor is the template's staff for a project that already has team: those whose names are taken left out, and
// no more than there is room for.
func (t Template) StaffFor(team []persona.Agent) []Hire {
	hires := slices.DeleteFunc(slices.Clone(t.Staff), func(h Hire) bool {
		return slices.ContainsFunc(team, func(a persona.Agent) bool { return strings.EqualFold(a.Name, h.Name) })
	})
	if room := persona.MaxTeam - len(team); len(hires) > room {
		hires = hires[:max(room, 0)]
	}
	return hires
}

// TemplateIDs are the templates' IDs, for a tool's schema.
func TemplateIDs() []string {
	ids := make([]string, len(Templates))
	for i, t := range Templates {
		ids[i] = t.ID
	}
	return ids
}
