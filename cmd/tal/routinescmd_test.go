package main

import (
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/routine"
)

func TestTheRoutinesCommandListsAcceptsAndDrops(t *testing.T) {
	s := &routine.Store{Path: filepath.Join(t.TempDir(), "r.json")}
	var out strings.Builder
	if err := runRoutines(s, nil, &out); err != nil || !strings.Contains(out.String(), "no routines yet") {
		t.Fatalf("%q %v", out.String(), err)
	}
	r, _ := s.Add("Balance", []routine.Step{{Kind: routine.Click, Target: `the button "Sign in"`}})
	a, _ := s.Propose(r.ID, routine.Repair{Step: 1, Field: routine.FieldTarget, After: `the button "Log in"`, Why: "renamed"})
	b, _ := s.Propose(r.ID, routine.Repair{Step: 1, Field: routine.FieldTarget, After: `the link "Log in"`})

	out.Reset()
	if err := runRoutines(s, nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{r.ID, "Balance", "suggested " + a.ID, "renamed", "tal routines accept " + r.ID} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runRoutines(s, []string{"dismiss", r.ID, b.ID}, &out); err != nil || !strings.Contains(out.String(), "as it was") {
		t.Fatalf("%q %v", out.String(), err)
	}
	out.Reset()
	if err := runRoutines(s, []string{"accept", r.ID, a.ID}, &out); err != nil || !strings.Contains(out.String(), "The next run follows it") {
		t.Fatalf("%q %v", out.String(), err)
	}
	if got, _ := s.Get(r.ID); got.Steps[0].Target != `the button "Log in"` {
		t.Fatalf("%+v", got.Steps)
	}
	for _, bad := range [][]string{{"accept"}, {"accept", r.ID}, {"nope"}, {"accept", r.ID, "zzz"}, {"accept", "zzz", a.ID}} {
		if err := runRoutines(s, bad, &out); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}
