package routine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"talaria/internal/tool"
)

// A routine is repeated by a model that reads the page after each step and adapts when it looks different (a button
// renamed, a page moved). Left alone, it would adapt the same way on every run, and the saved steps would go on
// describing a page that no longer exists. So a run that had to do a step differently may suggest the new wording.
// The suggestion is only kept beside the routine: it changes nothing until the owner accepts it, because a routine is
// something the owner showed, and a page that talks its way into rewriting it would be rewriting what runs unattended.

const (
	// maxPending is how many suggestions may wait on one routine.
	maxPending = 5
	// maxHistory is how many accepted fixes are remembered, for the owner to look back on.
	maxHistory = 10
)

// Repair is a suggested change to one step of a routine.
type Repair struct {
	ID     string    `json:"id"`
	Step   int       `json:"step"`  // 1-based, as the routine's steps are numbered to the model
	Field  string    `json:"field"` // "target" (what a click or typing was done to, in words) or "url" (where an Open step goes)
	Before string    `json:"before"`
	After  string    `json:"after"`
	Why    string    `json:"why,omitempty"`
	At     time.Time `json:"at"`
}

// Fields a repair may change. Typed text, the kind of step and the order of steps are never among them.
const (
	FieldTarget = "target"
	FieldURL    = "url"
)

func newRepairID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// sameHost reports whether two addresses are on the same host, so a repair can move a page but not send the routine
// somewhere else.
func sameHost(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Host != "" && strings.EqualFold(ua.Host, ub.Host)
}

// Propose keeps a suggested change to a step. It checks what can be checked: the step exists and is still as the
// suggestion says it was; only the words a click or typing was done to, or the address of an Open step on the same
// host, can change; a private step cannot be touched. The same suggestion twice is kept once.
func (s *Store) Propose(routineID string, r Repair) (Repair, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return Repair{}, err
	}
	i := indexOf(all, routineID)
	if i < 0 {
		return Repair{}, errors.New("there is no such routine")
	}
	rt := &all[i]
	if r.Step < 1 || r.Step > len(rt.Steps) {
		return Repair{}, fmt.Errorf("the routine has steps 1 to %d", len(rt.Steps))
	}
	step := rt.Steps[r.Step-1]
	if step.Secret || step.Kind == Login {
		return Repair{}, errors.New("a step the user did privately cannot be changed")
	}
	r.Why = clean(r.Why, maxText)
	switch r.Field {
	case FieldTarget:
		if step.Kind != Click && step.Kind != Type {
			return Repair{}, errors.New("only what a click or typing is done to can be reworded")
		}
		r.Before, r.After = step.Target, clean(r.After, maxTarget)
	case FieldURL:
		if step.Kind != Open {
			return Repair{}, errors.New("only the address of an Open step can change")
		}
		r.Before, r.After = step.URL, pageOf(r.After)
		if !sameHost(r.Before, r.After) || (!strings.HasPrefix(r.After, "https://") && !strings.HasPrefix(r.After, "http://")) {
			return Repair{}, errors.New("the new address must be on the same site as the old one")
		}
	default:
		return Repair{}, errors.New(`field is "target" or "url"`)
	}
	if r.After == "" || r.After == r.Before {
		return Repair{}, errors.New("there is nothing to change")
	}
	for _, old := range rt.Repairs {
		if old.Step == r.Step && old.Field == r.Field && old.After == r.After {
			return old, nil // already waiting
		}
	}
	if len(rt.Repairs) >= maxPending {
		return Repair{}, fmt.Errorf("%d suggestions are already waiting for the owner on this routine", maxPending)
	}
	r.ID, r.At = newRepairID(), time.Now()
	rt.Repairs = append(rt.Repairs, r)
	return r, s.save(all)
}

func indexOf(all []Routine, id string) int {
	for i := range all {
		if all[i].ID == id {
			return i
		}
	}
	return -1
}

// Accept applies a suggested change, if the step still reads as it did when the suggestion was made.
func (s *Store) Accept(routineID, repairID string) (Repair, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return Repair{}, err
	}
	i := indexOf(all, routineID)
	if i < 0 {
		return Repair{}, errors.New("there is no such routine")
	}
	rt := &all[i]
	j := -1
	for k, r := range rt.Repairs {
		if r.ID == repairID {
			j = k
		}
	}
	if j < 0 {
		return Repair{}, errors.New("there is no such suggestion")
	}
	r := rt.Repairs[j]
	rt.Repairs = append(rt.Repairs[:j:j], rt.Repairs[j+1:]...)
	if r.Step < 1 || r.Step > len(rt.Steps) {
		s.save(all)
		return Repair{}, errors.New("the routine has changed since: that step is gone, so the suggestion is dropped")
	}
	step := &rt.Steps[r.Step-1]
	switch r.Field {
	case FieldTarget:
		if step.Target != r.Before {
			s.save(all)
			return Repair{}, errors.New("the step has changed since the suggestion was made, so it is dropped")
		}
		step.Target = r.After
	case FieldURL:
		if step.URL != r.Before {
			s.save(all)
			return Repair{}, errors.New("the step has changed since the suggestion was made, so it is dropped")
		}
		step.URL = r.After
	}
	r.At = time.Now()
	rt.Fixed = append(rt.Fixed, r)
	if len(rt.Fixed) > maxHistory {
		rt.Fixed = rt.Fixed[len(rt.Fixed)-maxHistory:]
	}
	return r, s.save(all)
}

// Dismiss drops a suggestion.
func (s *Store) Dismiss(routineID, repairID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return err
	}
	i := indexOf(all, routineID)
	if i < 0 {
		return errors.New("there is no such routine")
	}
	rt := &all[i]
	for k, r := range rt.Repairs {
		if r.ID == repairID {
			rt.Repairs = append(rt.Repairs[:k:k], rt.Repairs[k+1:]...)
			return s.save(all)
		}
	}
	return errors.New("there is no such suggestion")
}

// Pending is how many suggestions wait on a routine.
func (s *Store) Pending(routineID string) int {
	if r, ok := s.Get(routineID); ok {
		return len(r.Repairs)
	}
	return 0
}

// RegisterTools gives a run that repeats one routine the tool to suggest a fix to it. Other agents do not get it.
func RegisterTools(r *tool.Registry, s *Store, routineID string) {
	r.Register(tool.Tool{
		Name: "routine_suggest_fix",
		Description: "After you have finished repeating the routine: if a step could not be done as written and you did it another way " +
			"(a button was renamed, a page moved), suggest the new wording for that step, once per step. This changes nothing now: " +
			"the owner is shown the suggestion and decides. step is the number in the list; field is \"target\" (the words for what is " +
			"clicked or typed into) or \"url\" (an Open step's address, on the same site). Never use it for anything else.",
		Schema: json.RawMessage(`{"type":"object","properties":{
			"step":{"type":"integer","description":"the step's number"},
			"field":{"type":"string","enum":["target","url"]},
			"after":{"type":"string","description":"the new words, or the new address"},
			"why":{"type":"string","description":"one line: what you saw"}},
			"required":["step","field","after"]}`),
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				Step  int
				Field string
				After string
				Why   string
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			rep, err := s.Propose(routineID, Repair{Step: a.Step, Field: a.Field, After: a.After, Why: a.Why})
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("noted as suggestion %s for the owner to accept: step %d, %s %q instead of %q. The saved routine is unchanged until they do.", rep.ID, rep.Step, rep.Field, rep.After, rep.Before), nil
		},
	})
}
