package routine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"talaria/internal/tool"
)

func repairRig(t *testing.T) (*Store, Routine) {
	t.Helper()
	s := &Store{Path: filepath.Join(t.TempDir(), "r.json")}
	r, err := s.Add("Check my balance", []Step{
		{Kind: Open, URL: "https://bank.example/login"},
		{Kind: Type, Target: `the field "Username"`, Text: "sam"},
		{Kind: Type, Target: `the field "Password"`, Secret: true},
		{Kind: Click, Target: `the button "Sign in"`},
		{Kind: Key},
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, r
}

func TestARepairWaitsForTheOwnerAndChangesNothingUntilAccepted(t *testing.T) {
	s, r := repairRig(t)
	rep, err := s.Propose(r.ID, Repair{Step: 4, Field: FieldTarget, After: `the button "Log in"`, Why: "the button was renamed"})
	if err != nil || rep.ID == "" || rep.Before != `the button "Sign in"` {
		t.Fatalf("%+v %v", rep, err)
	}
	got, _ := s.Get(r.ID)
	if got.Steps[3].Target != `the button "Sign in"` || len(got.Repairs) != 1 || s.Pending(r.ID) != 1 {
		t.Fatalf("a suggestion changed the routine: %+v", got)
	}
	if !strings.Contains(got.Prompt(), `Click the button "Sign in"`) {
		t.Fatalf("the next run must still follow the saved step:\n%s", got.Prompt())
	}
	// The same suggestion twice is kept once.
	if again, err := s.Propose(r.ID, Repair{Step: 4, Field: FieldTarget, After: `the button "Log in"`}); err != nil || again.ID != rep.ID || s.Pending(r.ID) != 1 {
		t.Fatalf("%+v %v", again, err)
	}

	f, err := s.Accept(r.ID, rep.ID)
	if err != nil || f.After != `the button "Log in"` {
		t.Fatalf("%+v %v", f, err)
	}
	got, _ = s.Get(r.ID)
	if got.Steps[3].Target != `the button "Log in"` || len(got.Repairs) != 0 || len(got.Fixed) != 1 {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got.Prompt(), `Click the button "Log in"`) || !strings.Contains(got.Prompt(), "routine_suggest_fix") {
		t.Fatalf("the next run follows the fix, and is told how to suggest one:\n%s", got.Prompt())
	}
	if _, err := s.Accept(r.ID, rep.ID); err == nil {
		t.Fatal("accepted twice")
	}
}

func TestOnlyWordsAndSameSiteAddressesCanBeSuggested(t *testing.T) {
	s, r := repairRig(t)
	for name, rep := range map[string]Repair{
		"another site":        {Step: 1, Field: FieldURL, After: "https://evil.example/login"},
		"a script address":    {Step: 1, Field: FieldURL, After: "javascript:alert(1)"},
		"a private step":      {Step: 3, Field: FieldTarget, After: "x"},
		"the typed text":      {Step: 2, Field: "text", After: "someone else"},
		"a key press":         {Step: 5, Field: FieldTarget, After: "x"},
		"a click's address":   {Step: 4, Field: FieldURL, After: "https://bank.example/x"},
		"a step that is not":  {Step: 9, Field: FieldTarget, After: "x"},
		"nothing different":   {Step: 4, Field: FieldTarget, After: `the button "Sign in"`},
		"nothing at all":      {Step: 4, Field: FieldTarget, After: "  "},
		"an open's wording":   {Step: 1, Field: FieldTarget, After: "x"},
		"step zero":           {Step: 0, Field: FieldTarget, After: "x"},
		"a field never named": {Step: 4, Field: "", After: "x"},
	} {
		if _, err := s.Propose(r.ID, rep); err == nil {
			t.Errorf("%s was accepted: %+v", name, rep)
		}
	}
	if _, err := s.Propose("nope", Repair{Step: 1, Field: FieldURL, After: "https://bank.example/signin"}); err == nil {
		t.Error("a routine that is not there")
	}
	// A page can move on the same site; the query is dropped, where tokens live.
	rep, err := s.Propose(r.ID, Repair{Step: 1, Field: FieldURL, After: "https://bank.example/signin?token=abc"})
	if err != nil || rep.After != "https://bank.example/signin" {
		t.Fatalf("%+v %v", rep, err)
	}
	if s.Pending(r.ID) != 1 {
		t.Fatal("nothing else should be waiting")
	}
}

func TestSuggestionsAreBoundedAndCanBeDroppedOrGoStale(t *testing.T) {
	s, r := repairRig(t)
	for i := 0; i < maxPending; i++ {
		if _, err := s.Propose(r.ID, Repair{Step: 4, Field: FieldTarget, After: strings.Repeat("a", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Propose(r.ID, Repair{Step: 4, Field: FieldTarget, After: "one too many"}); err == nil {
		t.Fatal("no limit on what waits")
	}
	got, _ := s.Get(r.ID)
	if err := s.Dismiss(r.ID, got.Repairs[0].ID); err != nil || s.Pending(r.ID) != maxPending-1 {
		t.Fatal("dismiss")
	}
	if err := s.Dismiss(r.ID, "nope"); err == nil {
		t.Fatal("dismissed what is not there")
	}

	// Accepting one makes the others, aimed at the old words, stale: they are refused and dropped.
	first := got.Repairs[1]
	second := got.Repairs[2]
	if _, err := s.Accept(r.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(r.ID, second.ID); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("%v", err)
	}
	if after, _ := s.Get(r.ID); len(after.Repairs) != maxPending-3 {
		t.Fatalf("the stale one stayed: %+v", after.Repairs)
	}
}

func TestTheRunOnlyGetsTheToolForItsOwnRoutine(t *testing.T) {
	s, r := repairRig(t)
	other, _ := s.Add("Another", []Step{{Kind: Click, Target: `the link "A"`}})
	reg := tool.NewRegistry()
	RegisterTools(reg, s, r.ID)
	tl, ok := reg.Get("routine_suggest_fix")
	if !ok || tl.NeedsApproval {
		t.Fatalf("%+v %v", tl, ok)
	}
	out, err := tl.Run(context.Background(), json.RawMessage(`{"step":4,"field":"target","after":"the button \"Log in\"","why":"renamed"}`))
	if err != nil || !strings.Contains(out, "unchanged until they do") {
		t.Fatalf("%q %v", out, err)
	}
	if s.Pending(r.ID) != 1 || s.Pending(other.ID) != 0 {
		t.Fatal("the suggestion went to the wrong routine")
	}
	if _, err := tl.Run(context.Background(), json.RawMessage(`{"step":1,"field":"url","after":"https://evil.example/"}`)); err == nil {
		t.Fatal("the tool let a run send the routine to another site")
	}
	if _, err := tl.Run(context.Background(), json.RawMessage(`not json`)); err == nil {
		t.Fatal("bad arguments")
	}
}
