package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talaria/internal/provider"
)

func heldFileOf(t *testing.T, path string) heldFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f heldFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func wipeHeld(token string, started bool) Held {
	return Held{Token: token, Chat: 1, Name: "wipe", Tool: "wipe", Args: `{"dir":"/tmp/old"}`, Shown: "delete /tmp/old", Task: "clean out the old folder", At: time.Now(), Started: started}
}

func TestTheStoreTellsAStopBeforeTheCallFromAStopDuringIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.json")
	s := &HeldStore{Path: path}
	for _, tok := range []string{"a", "b", "c"} {
		if err := s.Add(wipeHeld(tok, false)); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := s.Allow("a"); !ok {
		t.Fatal("allow")
	}
	if _, ok := s.Allow("b"); !ok {
		t.Fatal("allow")
	}
	if !s.Start("b") || s.Start("nope") {
		t.Fatal("start marks the request that is running, and only that")
	}
	if got := s.List(); len(got) != 1 || got[0].Token != "c" {
		t.Fatalf("still waiting: %+v", got)
	}

	// The program stops here; the next one reads the file.
	again := &HeldStore{Path: path}
	unstarted, doubtful := again.Recover()
	if len(unstarted) != 1 || unstarted[0].Token != "a" || len(doubtful) != 1 || doubtful[0].Token != "b" {
		t.Fatalf("unstarted %+v doubtful %+v", unstarted, doubtful)
	}
	if got := again.DoubtfulFor(1); len(got) != 1 || got[0].Token != "b" || len(again.DoubtfulFor(2)) != 0 {
		t.Fatalf("%+v", got)
	}
	// Recovering twice must not turn the unstarted one into anything else, nor lose it before it is finished.
	if u, d := (&HeldStore{Path: path}).Recover(); len(u) != 1 || len(d) != 0 {
		t.Fatalf("a second stop: %+v %+v", u, d)
	}
	again.Finish("a")
	if u, _ := (&HeldStore{Path: path}).Recover(); len(u) != 0 {
		t.Fatalf("a finished request came back: %+v", u)
	}
	again.Settle(1, "wipe", `{"dir":"/tmp/old"}`)
	if len(again.DoubtfulFor(1)) != 0 || len(heldFileOf(t, path).Doubtful) != 0 {
		t.Fatal("settled, and still doubtful")
	}
}

// A yes the user gave, that Talaria stopped before acting on, is acted on at the next start: it never began.
func TestAnAllowedCallThatNeverBeganIsCarriedOutAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.json")
	seed := &HeldStore{Path: path}
	seed.Add(wipeHeld("tok", false))
	seed.Allow("tok")

	model := &heldModel{replies: []provider.Message{{Role: provider.RoleAssistant, Content: "All cleared."}}}
	wl := &wipeLog{}
	e, f, cancel := heldEngine(t, path, model, wl)
	defer cancel()

	waitFor(t, "the call to be carried out", func() bool { return len(wl.get()) == 1 })
	waitFor(t, "the work to be taken up again", func() bool { return said(f, "All cleared.") })
	if !strings.Contains(model.lastUser(), "has now been carried out") {
		t.Errorf("the agent was not told it was carried out: %q", model.lastUser())
	}
	waitFor(t, "it to be finished with", func() bool {
		hf := heldFileOf(t, path)
		return len(hf.Running) == 0
	})
	if hf := heldFileOf(t, path); len(hf.Doubtful) != 0 || len(hf.Held) != 0 {
		t.Errorf("%+v", hf)
	}
	_ = e
}

// A call that had begun when Talaria stopped may have taken effect: it is never run again by itself, the user is told,
// and if the agent proposes the same call it is asked about, with the warning.
func TestAnAllowedCallThatHadBegunIsNeverRunAgainAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.json")
	seed := &HeldStore{Path: path}
	seed.Add(wipeHeld("tok", true))
	seed.Allow("tok")
	seed.Start("tok")

	model := &heldModel{replies: []provider.Message{wipeCall(), {Role: provider.RoleAssistant, Content: "Waiting."}}}
	wl := &wipeLog{}
	e, f, cancel := heldEngine(t, path, model, wl)
	defer cancel()

	waitFor(t, "the user to be told", func() bool { return said(f, "I do not know whether it finished") })
	if !said(f, "delete /tmp/old") || !said(f, "ask me again and I will ask you first") {
		t.Error("the message does not say what it was, or what to do")
	}
	time.Sleep(50 * time.Millisecond)
	if len(wl.get()) != 0 {
		t.Fatalf("a call that had begun was run again: %v", wl.get())
	}
	if hf := heldFileOf(t, path); len(hf.Running) != 0 || len(hf.Doubtful) != 1 {
		t.Fatalf("%+v", hf)
	}

	// The model proposes the same call in that chat: it is asked about, and says why.
	e.Incoming(1, 1, "clean out the old folder")
	waitFor(t, "an approval prompt", func() bool {
		for _, ev := range f.log() {
			if ev.Kind == "approval" && strings.Contains(ev.Text, "may already have happened") {
				return true
			}
		}
		return false
	})
	if len(wl.get()) != 0 {
		t.Fatal("run without asking")
	}
}

// Stopping while an allowed call runs leaves it in doubt, so the next start does not run it again.
func TestACallThatIsCutOffWhileItRunsIsLeftInDoubt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.json")
	model := &heldModel{replies: []provider.Message{wipeCall(), {Role: provider.RoleAssistant, Content: "Waiting for your OK."}}}
	wl := &wipeLog{block: make(chan struct{})}
	e, f, cancel := heldEngine(t, path, model, wl)

	e.Incoming(1, 1, "clean out the old folder")
	token := approvalToken(t, f)
	waitFor(t, "the agent to carry on", func() bool { return said(f, "Waiting for your OK") })
	if d, _ := e.Decide(token, 1, 1, ChoiceAllow); d != DecisionRecorded {
		t.Fatalf("decision %v", d)
	}
	waitFor(t, "the call to begin", func() bool { return heldFileOf(t, path).Running != nil && heldFileOf(t, path).Running[0].Started })

	cancel() // Talaria stops while the call runs
	e.Wait(5 * time.Second)
	waitFor(t, "the request to be left in doubt", func() bool { return len(heldFileOf(t, path).Doubtful) == 1 })
	if hf := heldFileOf(t, path); len(hf.Running) != 0 {
		t.Fatalf("%+v", hf)
	}

	// The next start tells the user and does not run it.
	model2 := &heldModel{}
	wl2 := &wipeLog{}
	_, f2, cancel2 := heldEngine(t, path, model2, wl2)
	defer cancel2()
	waitFor(t, "the user to be told", func() bool { return said(f2, "I do not know whether it finished") })
	time.Sleep(50 * time.Millisecond)
	if len(wl2.get()) != 0 || len(wl.get()) != 0 {
		t.Fatalf("it ran: %v %v", wl.get(), wl2.get())
	}
}

// An ordinary yes leaves nothing behind.
func TestAnAnsweredRequestLeavesNothingRunning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.json")
	model := &heldModel{replies: []provider.Message{wipeCall(), {Role: provider.RoleAssistant, Content: "Waiting for your OK."}, {Role: provider.RoleAssistant, Content: "All cleared."}}}
	wl := &wipeLog{}
	e, f, cancel := heldEngine(t, path, model, wl)
	defer cancel()
	e.Incoming(1, 1, "clean out the old folder")
	token := approvalToken(t, f)
	waitFor(t, "the agent to carry on", func() bool { return said(f, "Waiting for your OK") })
	e.Decide(token, 1, 1, ChoiceAllow)
	waitFor(t, "it to finish", func() bool { return said(f, "All cleared.") })
	waitFor(t, "nothing to be running", func() bool {
		hf := heldFileOf(t, path)
		return len(hf.Running) == 0 && len(hf.Held) == 0
	})
	if hf := heldFileOf(t, path); len(hf.Doubtful) != 0 || len(wl.get()) != 1 {
		t.Fatalf("%+v %v", hf, wl.get())
	}
}
