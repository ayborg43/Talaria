package project

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	return &Store{Path: filepath.Join(t.TempDir(), "sessions.db")}
}

func mustAdd(t *testing.T, s *Store, p Project) Project {
	t.Helper()
	got, err := s.Add(p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAddGivesEachProjectItsOwnChat(t *testing.T) {
	s := testStore(t)
	a := mustAdd(t, s, Project{Name: "  Acme   Shoes ", Brief: "sell shoes", SpendPerDay: 5})
	b := mustAdd(t, s, Project{Name: "Beta", SpendPerDay: 2, Running: 1})
	if a.Name != "Acme Shoes" || a.Status != Active || a.Running != 2 || a.ChatID <= ChatBase || b.ChatID == a.ChatID {
		t.Fatalf("a = %+v, b = %+v", a, b)
	}
	if got, ok := s.ByChat(Gateway, b.ChatID); !ok || got.ID != b.ID {
		t.Fatalf("ByChat = %+v, %v", got, ok)
	}
	for _, c := range []struct {
		gw   string
		chat int64
	}{{"telegram", b.ChatID}, {Gateway, 1}, {Gateway, b.ChatID + 100}} {
		if _, ok := s.ByChat(c.gw, c.chat); ok {
			t.Errorf("%s/%d was taken for a project", c.gw, c.chat)
		}
	}
	if list, _ := (&Store{Path: s.Path}).List(); len(list) != 2 || list[0].ID != a.ID {
		t.Fatalf("list = %+v", list)
	}
}

func TestAChatIsNeverHandedOutTwice(t *testing.T) {
	s := testStore(t)
	a := mustAdd(t, s, Project{Name: "A", SpendPerDay: 1})
	s.Update(a.ID, func(p *Project) { p.Status = Archived })
	if err := s.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	b := mustAdd(t, s, Project{Name: "B", SpendPerDay: 1})
	if b.ChatID <= a.ChatID {
		t.Fatalf("B got chat %d after A's %d was removed", b.ChatID, a.ChatID)
	}
}

func TestAddRefusesBadProjects(t *testing.T) {
	s := testStore(t)
	mustAdd(t, s, Project{Name: "Taken", SpendPerDay: 1})
	for name, p := range map[string]Project{
		"no name":      {SpendPerDay: 1},
		"long name":    {Name: strings.Repeat("x", MaxNameRunes+1), SpendPerDay: 1},
		"long brief":   {Name: "x", Brief: strings.Repeat("y", MaxBriefRunes+1), SpendPerDay: 1},
		"no limit":     {Name: "x"},
		"huge limit":   {Name: "x", SpendPerDay: MaxSpendPerDay + 1},
		"too many":     {Name: "x", SpendPerDay: 1, Running: MaxRunning + 1},
		"same name":    {Name: "taken", SpendPerDay: 1},
		"negative run": {Name: "x", SpendPerDay: 1, Running: -1},
	} {
		if _, err := s.Add(p); err == nil {
			t.Errorf("%s: was kept", name)
		}
	}
}

func TestOpenProjectsAreBounded(t *testing.T) {
	s := testStore(t)
	var first Project
	for i := range MaxProjects {
		p := mustAdd(t, s, Project{Name: fmt.Sprint("p", i), SpendPerDay: 1})
		if i == 0 {
			first = p
		}
	}
	if _, err := s.Add(Project{Name: "one more", SpendPerDay: 1}); err == nil {
		t.Fatal("more projects than the limit")
	}
	if _, err := s.Update(first.ID, func(p *Project) { p.Status = Archived }); err != nil {
		t.Fatal(err)
	}
	extra := mustAdd(t, s, Project{Name: "one more", SpendPerDay: 1})
	if _, err := s.Update(first.ID, func(p *Project) { p.Status = Active }); err == nil {
		t.Fatal("an archived project came back past the limit")
	}
	_ = extra
}

func TestUpdateKeepsIdentity(t *testing.T) {
	s := testStore(t)
	a := mustAdd(t, s, Project{Name: "A", SpendPerDay: 1})
	mustAdd(t, s, Project{Name: "B", SpendPerDay: 1})
	got, err := s.Update(a.ID, func(p *Project) {
		p.ID, p.ChatID, p.Name, p.Brief, p.SpendPerDay, p.Status = "evil", 1, "A2", "new brief", 3, Paused
	})
	if err != nil || got.ID != a.ID || got.ChatID != a.ChatID || got.Name != "A2" || got.SpendPerDay != 3 || got.Status != Paused {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := s.Update(a.ID, func(p *Project) { p.Name = "b" }); err == nil {
		t.Fatal("renamed onto another project's name")
	}
	if _, err := s.Update(a.ID, func(p *Project) { p.SpendPerDay = 0 }); err == nil {
		t.Fatal("the limit was taken away")
	}
	if err := s.Delete(a.ID); err == nil {
		t.Fatal("a project that is not archived was deleted")
	}
}

func TestFeedKeepsTheNewest(t *testing.T) {
	s := testStore(t)
	at := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { at = at.Add(time.Second); return at }
	a := mustAdd(t, s, Project{Name: "A", SpendPerDay: 1})
	for i := range MaxFeed + 5 {
		if err := s.Report(a.ID, fmt.Sprint("report ", i)); err != nil {
			t.Fatal(err)
		}
	}
	s.Report(a.ID, "   ")
	feed, err := s.Feed(a.ID, 0)
	if err != nil || len(feed) != MaxFeed || feed[0].Text != fmt.Sprint("report ", MaxFeed+4) {
		t.Fatalf("feed has %d, first %+v, %v", len(feed), feed[0], err)
	}
	if few, _ := s.Feed(a.ID, 3); len(few) != 3 {
		t.Fatalf("asked for 3, got %d", len(few))
	}
}
