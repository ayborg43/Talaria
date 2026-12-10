package project

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEveryTemplateHiresCleanly(t *testing.T) {
	st, p := staffRig(t)
	seen := map[string]bool{}
	for _, tm := range Templates {
		if seen[tm.ID] || tm.Name == "" || !strings.Contains(tm.Brief, "[") {
			t.Fatalf("template %q: id repeated, no name, or no blanks to fill", tm.ID)
		}
		seen[tm.ID] = true
		staff, err := st.Roster(p, nil, tm.Staff)
		if err != nil {
			t.Fatalf("%s: %v", tm.Name, err)
		}
		for i, a := range staff {
			want := "cheap"
			if tm.Staff[i].Weight == Demanding {
				want = "strong"
			}
			if a.Profile != want {
				t.Fatalf("%s %s got %s, want %s", tm.Name, a.Name, a.Profile, want)
			}
		}
		if _, err := Check(Project{Name: tm.Name, Brief: tm.Brief, SpendPerDay: 1}); err != nil {
			t.Fatalf("%s: %v", tm.Name, err)
		}
	}
	if tm, ok := TemplateOf("saas startup"); !ok || tm.ID != "saas" {
		t.Fatal("a template is found by its name")
	}
}

func TestAProjectIsExportedAndImportedPaused(t *testing.T) {
	st, _ := staffRig(t)
	s := testStore(t)
	p, err := s.Add(Project{Name: "Acme", Brief: "Sell shoes.", SpendPerDay: 5, AutoPlan: true})
	if err != nil {
		t.Fatal(err)
	}
	staff, err := st.Roster(p, nil, []Hire{hire("Marketer", "Mia", Routine), hire("Strategist", "Bo", Demanding), hire("Writer", "Ola", Routine)})
	if err != nil {
		t.Fatal(err)
	}
	hired, err := st.Hire(staff)
	if err != nil {
		t.Fatal(err)
	}
	mia, bo, ola := hired[0], hired[1], hired[2]
	st.Agents.SetPaused(bo.ID, true)
	s.Update(p.ID, func(q *Project) { q.Lead = mia.ID })
	s.SetNotes(p.ID, "", "Our shops: Lagos.")
	s.SetNotes(p.ID, mia.ID, "Mia's own notes.")
	s.Log(p.ID, mia.ID, "Mia", EntryReport, "Done: found 20 shops.")
	s.Log(p.ID, ola.ID, "Ola", EntryResult, "Ola wrote a post.")
	s.Log(p.ID, "", "you", EntryInstruction, "Focus on Lagos.")
	st.Agents.Remove(ola.ID) // let go: its journal stays under its name
	p, _ = s.Get(p.ID)

	e, err := st.Export(s, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Staff) != 2 || e.Lead != "Mia" || e.Staff[0].Weight != Routine || e.Staff[1].Weight != Demanding || !e.Staff[1].Paused ||
		e.Staff[0].Notes != "Mia's own notes." || e.Notes != "Our shops: Lagos." || len(e.Journal) != 3 || e.Journal[0].Staff != "Mia" || e.Journal[1].Staff != "Ola" {
		t.Fatalf("%+v", e)
	}
	raw, _ := json.Marshal(e)

	// Another machine, with other model names.
	st2, _ := staffRig(t)
	st2.Models = func() []Model {
		return []Model{{Name: "small", Session: 0.01, Priced: true}, {Name: "big", Session: 0.5, Priced: true}}
	}
	s2 := testStore(t)
	s2.Add(Project{Name: "Acme", SpendPerDay: 1})
	var back Export
	json.Unmarshal(raw, &back)
	q, notes, err := st2.Import(s2, back)
	if err != nil {
		t.Fatal(err)
	}
	if q.Name != "Acme (2)" || q.Status != Paused || !q.AutoPlan || q.Brief != "Sell shoes." || len(notes) != 3 {
		t.Fatalf("%+v %q", q, notes)
	}
	team := st2.Agents.Team(q.ID)
	if len(team) != 2 || team[0].Profile != "small" || team[1].Profile != "big" || !team[1].Paused || q.Lead != team[0].ID {
		t.Fatalf("%+v lead %s", team, q.Lead)
	}
	if n, _ := s2.Notes(q.ID, ""); n != "Our shops: Lagos." {
		t.Fatal(n)
	}
	if n, _ := s2.Notes(q.ID, team[0].ID); n != "Mia's own notes." {
		t.Fatal(n)
	}
	j, _ := s2.Journal(q.ID, "", 90)
	if len(j) != 3 {
		t.Fatalf("%+v", j)
	}
	if mine, _ := s2.Journal(q.ID, team[0].ID, 90); len(mine) != 1 || mine[0].Text != "Done: found 20 shops." {
		t.Fatalf("%+v", mine)
	}

	for _, bad := range []Export{{Format: "other", Version: 1}, {Format: ExportFormat, Version: 9}} {
		if _, _, err := st2.Import(s2, bad); err == nil {
			t.Fatalf("%+v was taken", bad)
		}
	}
	// A roster that cannot be hired leaves nothing behind.
	bad := back
	bad.Name = "Broken"
	bad.Staff = []ExportStaff{{Hire: Hire{Role: "X", Name: "Bad", Instructions: "x", Scopes: []string{"nowhere"}}}}
	if _, _, err := st2.Import(s2, bad); err == nil {
		t.Fatal("a staff member with an unknown tool area was hired")
	}
	if list, _ := s2.List(); len(list) != 2 {
		t.Fatalf("%d projects after a failed import", len(list))
	}
}
