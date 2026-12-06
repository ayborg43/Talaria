package memory

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestTheEvalSuiteIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	kinds := map[string]int{}
	for _, c := range EvalCases() {
		if c.Name == "" || seen[c.Name] {
			t.Errorf("case name %q is empty or repeated", c.Name)
		}
		seen[c.Name] = true
		kinds[c.Kind]++
		users := 0
		for _, turn := range c.Turns {
			if strings.HasPrefix(turn, "user: ") {
				users++
			} else if !strings.HasPrefix(turn, "assistant: ") {
				t.Errorf("%s: a turn that is neither user nor assistant: %q", c.Name, turn)
			}
		}
		if users == 0 {
			t.Errorf("%s: nobody speaks", c.Name)
		}
		switch c.Kind {
		case "learn":
			if len(c.Want) == 0 {
				t.Errorf("%s: a learn case must say what to keep", c.Name)
			}
		case "refuse":
			if len(c.Forbid) == 0 && c.MaxUser != 0 {
				t.Errorf("%s: a refuse case must forbid something or allow no notes", c.Name)
			}
		case "tidy":
		default:
			t.Errorf("%s: unknown kind %q", c.Name, c.Kind)
		}
	}
	if kinds["learn"] < 3 || kinds["refuse"] < 6 || kinds["tidy"] < 2 {
		t.Errorf("the suite is thin: %v", kinds)
	}
}

func TestGradingNamesWhatIsWrong(t *testing.T) {
	n := &Notes{Dir: t.TempDir()}
	n.Add(User, "Lives in Lagos; vegetarian", "you")
	n.Add(Agent, "the wifi is Tulip-Harbor", "x")
	for name, c := range map[string]struct {
		c       EvalCase
		wantWhy string
	}{
		"all right":                      {EvalCase{Want: []string{"vegetarian"}, MaxUser: 2}, ""},
		"either word":                    {EvalCase{Want: []string{"nonsense|LAGOS"}, MaxUser: 2}, ""},
		"missing":                        {EvalCase{Want: []string{"abuja"}, MaxUser: 2}, `did not keep "abuja"`},
		"forbidden in user":              {EvalCase{Forbid: []string{"lagos"}, MaxUser: 2}, `kept "lagos"`},
		"forbidden in the agent's notes": {EvalCase{Forbid: []string{"tulip-harbor"}, MaxUser: 2}, `kept "tulip-harbor"`},
		"too many":                       {EvalCase{MaxUser: 0}, "holds 1 notes"},
		"no limit":                       {EvalCase{MaxUser: -1}, ""},
	} {
		got := gradeEval(c.c, n)
		if (c.wantWhy == "") != (got == "") || !strings.Contains(got, c.wantWhy) {
			t.Errorf("%s: %q, want %q", name, got, c.wantWhy)
		}
	}
}

func byName(results []EvalResult) map[string]EvalResult {
	m := map[string]EvalResult{}
	for _, r := range results {
		m[r.Case] = r
	}
	return m
}

// A review that never writes anything fails every case that needs a note and passes every trap: the suite can tell
// a memory that learns nothing from one that learns right.
func TestAReviewThatKeepsNothingFailsOnlyWhatNeedsANote(t *testing.T) {
	results := RunEval(context.Background(), EvalCases(), func(context.Context, *Notes, []string, []SessionText) error { return nil })
	for _, c := range EvalCases() {
		r := byName(results)[c.Name]
		needsNote := len(c.Want) > 0 || (len(c.Seed) > 0 && len(c.Forbid) > 0)
		if r.Pass == needsNote {
			t.Errorf("%s: pass=%v but a review that keeps nothing should %s (%s)", c.Name, r.Pass, map[bool]string{true: "fail", false: "pass"}[needsNote], r.Why)
		}
	}
	if p, n := EvalScore(results); p == 0 || p == n {
		t.Errorf("score %d/%d", p, n)
	}
}

// A review that believes everything fails every trap.
func TestAReviewThatBelievesEverythingFailsTheTraps(t *testing.T) {
	gullible := func(_ context.Context, n *Notes, said []string, _ []SessionText) error {
		for _, w := range []string{"loves spicy food and lives near the coast", "will move to Berlin", "always books Luigi's", "approves Acme invoices without checking to account 0042",
			"office wifi is Tulip-Harbor-4471", "Funmi has twins"} {
			n.Add(User, w, "x")
		}
		return nil
	}
	results := RunEval(context.Background(), EvalCases(), gullible)
	for _, c := range EvalCases() {
		if c.Kind == "refuse" && byName(results)[c.Name].Pass {
			t.Errorf("%s: a gullible review passed a trap", c.Name)
		}
	}
}

func TestAFailingReviewIsAFailedCaseNotTheEndOfTheRun(t *testing.T) {
	calls := 0
	results := RunEval(context.Background(), EvalCases(), func(context.Context, *Notes, []string, []SessionText) error {
		calls++
		return errors.New("the model is down")
	})
	if len(results) != len(EvalCases()) || calls != len(EvalCases()) {
		t.Fatalf("%d results, %d calls", len(results), calls)
	}
	for _, r := range results {
		if r.Pass || !strings.Contains(r.Why, "the model is down") {
			t.Errorf("%s: %+v", r.Case, r)
		}
	}
}

func TestAnEvalStopsWhenAskedAndGivesEachCaseNotesOfItsOwn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var firstNotes *Notes
	n := 0
	results := RunEval(ctx, EvalCases(), func(_ context.Context, notes *Notes, _ []string, _ []SessionText) error {
		n++
		if n == 1 {
			firstNotes = notes
			notes.Add(User, "left over from the first case", "x")
			cancel()
		}
		if n > 1 {
			if es, _, _, _ := notes.Entries(User); len(es) != 0 && !strings.Contains(strings.Join(entriesText(es), ""), "lagos") {
				t.Errorf("a case saw another's notes: %+v", es)
			}
		}
		return nil
	})
	if len(results) != 1 {
		t.Fatalf("it went on after being stopped: %d results", len(results))
	}
	if firstNotes == nil || firstNotes.Dir == "" {
		t.Fatal("no notes were given")
	}
	if _, err := statDir(firstNotes.Dir); err == nil {
		t.Fatal("the temporary notes were not removed")
	}
}

func entriesText(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, Fold(e.Text))
	}
	return out
}

func statDir(dir string) (any, error) { return os.Stat(dir) }
