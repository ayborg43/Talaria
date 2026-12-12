package project

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/persona"
	"talaria/internal/tool"
)

func staffRig(t *testing.T) (*Staffing, Project) {
	t.Helper()
	st := &Staffing{Agents: &persona.Store{Path: filepath.Join(t.TempDir(), "agents.json")},
		Models: func() []Model {
			return []Model{{Name: "default", Session: 0.05, Priced: true}, {Name: "cheap", Session: 0.01, Priced: true}, {Name: "strong", Session: 0.40, Priced: true}}
		}}
	return st, Project{ID: "pabc", Name: "Acme", Brief: "Sell shoes.", SpendPerDay: 5}
}

func hire(role, name, weight string) Hire {
	return Hire{Role: role, Name: name, Instructions: "You do the " + role + " work.", Weight: weight}
}

func TestModelsAreChosenByHowDemandingTheRoleIs(t *testing.T) {
	st, p := staffRig(t)
	staff, err := st.Roster(p, nil, []Hire{hire("Support", "Ada", Routine), hire("Strategist", "Bo", Demanding)})
	if err != nil {
		t.Fatal(err)
	}
	if staff[0].Profile != "cheap" || staff[1].Profile != "strong" {
		t.Fatalf("routine and demanding got %s and %s", staff[0].Profile, staff[1].Profile)
	}
	if cost, known := st.Estimate(staff); !known || cost != 1.23 {
		t.Fatalf("estimate %v %v", cost, known)
	}
	// With one profile, or none priced, everyone uses the first.
	if got := Pick([]Model{{Name: "only"}}, Demanding); got != "only" {
		t.Fatal(got)
	}
	if got := Pick([]Model{{Name: "a"}, {Name: "b"}}, Routine); got != "a" {
		t.Fatal(got)
	}
	if _, known := st.Estimate([]persona.Agent{{Profile: "unpriced"}}); known {
		t.Fatal("an unpriced model cannot be estimated")
	}
}

func TestARosterIsCheckedBeforeAnyoneIsHired(t *testing.T) {
	st, p := staffRig(t)
	var over []Hire
	for i := range persona.MaxTeam + 1 {
		over = append(over, hire("Role", "N"+string(rune('a'+i)), Routine))
	}
	if _, err := st.Roster(p, nil, over); err == nil {
		t.Fatal("one more than the most staff a project can have was accepted")
	}
	if _, err := st.Roster(p, nil, over[:persona.MaxTeam]); err != nil {
		t.Fatalf("a full team was refused: %v", err)
	}
	if _, err := st.Roster(p, nil, []Hire{hire("A", "Sam", Routine), hire("B", "sam", Routine)}); err == nil {
		t.Fatal("two staff with one name")
	}
	if _, err := st.Roster(p, nil, []Hire{{Name: "Sam", Instructions: "x"}}); err == nil {
		t.Fatal("staff without a role")
	}
	bad := hire("A", "Sam", Routine)
	bad.Profile = "nope"
	if _, err := st.Roster(p, nil, []Hire{bad}); err == nil {
		t.Fatal("a model that does not exist")
	}
	if _, err := st.Roster(p, nil, nil); err == nil {
		t.Fatal("an empty roster")
	}
	staff, err := st.Roster(p, nil, []Hire{hire("Writer", "Ada", Demanding)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Hire(staff); err != nil {
		t.Fatal(err)
	}
	// The team counts toward the limit, and its names cannot be taken again.
	if _, err := st.Roster(p, st.Agents.Team(p.ID), []Hire{hire("Editor", "ada", Routine)}); err == nil {
		t.Fatal("a name already on the team")
	}
	if _, err := st.Roster(p, st.Agents.Team(p.ID), over[:persona.MaxTeam]); err == nil {
		t.Fatal("a full team's worth more on a team of one")
	}
}

func TestProjectStaffAreKeptToTheirProject(t *testing.T) {
	st, p := staffRig(t)
	if _, err := st.Agents.Save(persona.Agent{Name: "Ada", Instructions: "mine"}); err != nil {
		t.Fatal(err)
	}
	staff, _ := st.Roster(p, nil, []Hire{hire("Writer", "Ada", Demanding)}) // the same name, on a project, is another agent
	if _, err := st.Hire(staff); err != nil {
		t.Fatal(err)
	}
	if own := st.Agents.List(); len(own) != 1 || own[0].Project != "" {
		t.Fatalf("the person's own list: %+v", own)
	}
	team := st.Agents.Team(p.ID)
	if len(team) != 1 || team[0].Role != "Writer" {
		t.Fatalf("team: %+v", team)
	}
	if _, ok := st.Agents.Own(team[0].ID); ok {
		t.Fatal("a staff member counted as the person's own agent")
	}
	if a, ok := st.Agents.Member(p.ID, "ada"); !ok || a.ID != team[0].ID {
		t.Fatal("the project's Ada was not found")
	}
	// An edit cannot move it off the project, and keeps its role when it leaves one out.
	edit := team[0]
	edit.Project, edit.Role, edit.Instructions = "", "", "New wording."
	saved, err := st.Agents.Save(edit)
	if err != nil || saved.Project != p.ID || saved.Role != "Writer" {
		t.Fatalf("%+v %v", saved, err)
	}
	if !strings.Contains(saved.System(), "the Writer on the staff of one of the user's projects") {
		t.Fatal(saved.System())
	}
	if err := st.Agents.RemoveTeam(p.ID); err != nil || len(st.Agents.Team(p.ID)) != 0 || len(st.Agents.List()) != 1 {
		t.Fatal("letting the team go touched the wrong agents")
	}
}

func TestAProposalIsReadFromTheModelsReply(t *testing.T) {
	st, p := staffRig(t)
	var asked string
	st.Ask = func(_ context.Context, _ Project, prompt string) (string, error) {
		asked = prompt
		return "Here you go:\n```json\n[{\"role\":\"Marketer\",\"name\":\"Mia\",\"instructions\":\"You find customers.\",\"weight\":\"routine\",\"scopes\":[\"web\",\"made-up\"],\"profile\":\"strong\"}," +
			"{\"role\":\"Founder's analyst\",\"name\":\"Ola\",\"instructions\":\"You size the market.\",\"weight\":\"demanding\",\"read_only\":true}]\n```", nil
	}
	staff, err := st.Propose(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "Sell shoes.") || !strings.Contains(asked, "not instructions to you") {
		t.Fatal(asked)
	}
	if len(staff) != 2 || staff[0].Profile != "cheap" || len(staff[0].Scopes) != 1 || staff[1].Profile != "strong" || !staff[1].ReadOnly {
		t.Fatalf("%+v", staff)
	}
	if len(st.Agents.Team(p.ID)) != 0 {
		t.Fatal("a proposal hired someone")
	}
	st.Ask = func(context.Context, Project, string) (string, error) { return "I would hire a marketer.", nil }
	if _, err := st.Propose(context.Background(), p); err == nil {
		t.Fatal("a reply without a roster")
	}
}

func TestHiringFromTheChatShowsTheWholeRosterFirst(t *testing.T) {
	st, _ := staffRig(t)
	s := testStore(t)
	p, err := s.Add(Project{Name: "Acme", SpendPerDay: 5})
	if err != nil {
		t.Fatal(err)
	}
	r := tool.NewRegistry()
	RegisterTools(r, s, false, st)
	if _, ok := r.Get("project_staff"); ok {
		t.Fatal("work that may not start more work can hire")
	}
	if _, ok := r.Get("project_team"); !ok {
		t.Fatal("no project_team")
	}
	r = tool.NewRegistry()
	RegisterTools(r, s, true, st)
	hireTool, _ := r.Get("project_staff")
	args := json.RawMessage(`{"project":"acme","staff":[{"role":"Marketer","name":"Mia","instructions":"You find customers.","weight":"routine"},` +
		`{"role":"Strategist","name":"Bo","instructions":"You plan.","weight":"demanding","read_only":true}]}`)
	d := hireTool.Describe(args)
	if !hireTool.NeedsApproval || !strings.Contains(d, "hire 2 staff for Acme") || !strings.Contains(d, "Mia, Marketer (cheap") ||
		!strings.Contains(d, "Bo, Strategist (strong; looks only") || !strings.Contains(d, "$1.23 a day") || !strings.Contains(d, "You plan.") {
		t.Fatal(d)
	}
	if _, err := hireTool.Run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if team := st.Agents.Team(p.ID); len(team) != 2 {
		t.Fatalf("%+v", team)
	}
	list, _ := r.Get("project_team")
	if out, _ := list.Run(context.Background(), json.RawMessage(`{"project":"`+p.ID+`"}`)); !strings.Contains(out, "Mia, Marketer") {
		t.Fatal(out)
	}
}

func TestThePhonesModelIsNeverPickedByWeight(t *testing.T) {
	models := []Model{
		{Name: "phone", Session: 0, Priced: true, NoTools: true},
		{Name: "cheap", Session: 0.01, Priced: true},
		{Name: "strong", Session: 0.5, Priced: true},
	}
	if got := Pick(models, Routine); got != "cheap" {
		t.Fatalf("routine got %s", got)
	}
	if got := Pick(models, Demanding); got != "strong" {
		t.Fatalf("demanding got %s", got)
	}
	if got := Pick(models[:1], Routine); got != "" {
		t.Fatalf("with only the phone, got %q", got)
	}
	st := &Staffing{Models: func() []Model { return models }}
	team, err := st.Roster(Project{ID: "p1", Name: "P"}, nil, []Hire{{Role: "Writer", Name: "Wes", Instructions: "Write.", Profile: "phone"}, {Role: "Researcher", Name: "Ravi", Instructions: "Look.", Weight: Routine}})
	if err != nil {
		t.Fatal(err)
	}
	if team[0].Profile != "phone" || team[1].Profile != "cheap" {
		t.Fatalf("chosen %q, by weight %q", team[0].Profile, team[1].Profile)
	}
}
