package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// HeldTTL is how long a request waits for an answer before it lapses.
const HeldTTL = 7 * 24 * time.Hour

// Held is a request for permission that waits for the user: the exact call the agent wanted to make, and what the
// user had asked for, so that once the user answers, even after Talaria has restarted, the call can be run (or dropped)
// and the work taken up again.
type Held struct {
	Token   string    `json:"token"`
	Chat    int64     `json:"chat"`
	Name    string    `json:"name"` // the tool as the user was told of it
	Tool    string    `json:"tool"` // the tool's own name
	Args    string    `json:"args"`
	Shown   string    `json:"shown,omitempty"` // what the user was asked about
	Why     string    `json:"why,omitempty"`
	Flagged bool      `json:"flagged,omitempty"`
	Task    string    `json:"task,omitempty"` // what the user had asked for when this came up
	At      time.Time `json:"at"`
	// Started is set, and written down, just before an allowed call is run. A request that was allowed and has no
	// mark never began; one that has it began, and if Talaria stopped before it was finished, nobody knows whether it
	// took effect.
	Started bool `json:"started,omitempty"`
	// Told is set once the user has been told that a doubtful request may or may not have happened.
	Told bool `json:"told,omitempty"`
}

// HeldStore keeps the requests that are waiting for an answer in a file, so they outlive a restart.
type HeldStore struct {
	Path string
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex
	loaded bool
	items  []Held // waiting for an answer
	// running is requests the user allowed that have not been finished with: queued to run, or running.
	running []Held
	// doubtful is allowed requests that began and may or may not have taken effect. They are never run again.
	doubtful []Held
}

func (s *HeldStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// load reads the file once and drops what has lapsed. mu must be held.
func (s *HeldStore) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.Path == "" {
		return
	}
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		return
	}
	var f heldFile
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	s.items, s.running, s.doubtful = f.Held, f.Running, f.Doubtful
	s.pruneLocked()
}

// heldFile is what is kept on disk.
type heldFile struct {
	Held     []Held `json:"held"`
	Running  []Held `json:"running,omitempty"`
	Doubtful []Held `json:"doubtful,omitempty"`
}

func (s *HeldStore) pruneLocked() {
	live := func(in []Held) []Held {
		keep := in[:0]
		for _, h := range in {
			if s.now().Sub(h.At) < HeldTTL {
				keep = append(keep, h)
			}
		}
		return keep
	}
	s.items, s.running, s.doubtful = live(s.items), live(s.running), live(s.doubtful)
}

// save writes the file atomically. mu must be held.
func (s *HeldStore) save() error {
	if s.Path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(heldFile{Held: s.items, Running: s.running, Doubtful: s.doubtful}, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

// Add keeps a request. It fails, and keeps nothing, if it cannot be written down.
func (s *HeldStore) Add(h Held) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	if h.At.IsZero() {
		h.At = s.now()
	}
	s.items = append(s.items, h)
	if err := s.save(); err != nil {
		s.items = s.items[:len(s.items)-1]
		return err
	}
	return nil
}

// Has reports whether a token names a request that is still waiting.
func (s *HeldStore) Has(token string) bool {
	_, ok := s.Get(token)
	return ok
}

// Get finds a waiting request.
func (s *HeldStore) Get(token string) (Held, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	for _, h := range s.items {
		if h.Token == token {
			return h, true
		}
	}
	return Held{}, false
}

// Count is how many requests are waiting for an answer now.
func (s *HeldStore) Count() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	return len(s.items)
}

// Take removes a request and returns it, once: a second answer finds nothing.
func (s *HeldStore) Take(token string) (Held, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	for i, h := range s.items {
		if h.Token == token {
			s.items = append(s.items[:i:i], s.items[i+1:]...)
			s.save()
			return h, true
		}
	}
	return Held{}, false
}

// Same finds a request already waiting for the same call in a chat, so asking twice does not pile up questions.
func (s *HeldStore) Same(chat int64, tool, args string) (Held, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	for _, h := range s.items {
		if h.Chat == chat && h.Tool == tool && h.Args == args {
			return h, true
		}
	}
	return Held{}, false
}

// List is every waiting request, oldest first.
func (s *HeldStore) List() []Held {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	return append([]Held(nil), s.items...)
}

// Allow moves a request the user said yes to from waiting to running, and writes that down before anything else is
// done with it: if Talaria stops now, the yes is not lost, and the request has not begun.
func (s *HeldStore) Allow(token string) (Held, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	for i, h := range s.items {
		if h.Token == token {
			s.items = append(s.items[:i:i], s.items[i+1:]...)
			s.running = append(s.running, h)
			s.save()
			return h, true
		}
	}
	return Held{}, false
}

// Start marks a running request as begun. It is written down before the call is made, so a stop at any point after
// it leaves the request in doubt, never "not run". It reports false if it could not be written down, and then the
// call must not be made: a call that cannot be recorded as begun could not be told from one that never did.
func (s *HeldStore) Start(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for i := range s.running {
		if s.running[i].Token == token {
			s.running[i].Started = true
			if err := s.save(); err != nil {
				s.running[i].Started = false
				return false
			}
			return true
		}
	}
	return false
}

// Finish forgets a running request that ended with a clear answer, whatever the answer was.
func (s *HeldStore) Finish(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for i, h := range s.running {
		if h.Token == token {
			s.running = append(s.running[:i:i], s.running[i+1:]...)
			s.save()
			return
		}
	}
}

// Doubt moves a running request that ended without a clear answer to the doubtful ones, which are kept for as long
// as a waiting request is and never run again.
func (s *HeldStore) Doubt(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	for i, h := range s.running {
		if h.Token == token {
			s.running = append(s.running[:i:i], s.running[i+1:]...)
			h.At = s.now()
			s.doubtful = append(s.doubtful, h)
			s.save()
			return
		}
	}
}

// Recover settles what a stop left running. A request that had not begun is returned to be run now: the user said
// yes to exactly that call and it never started. One that had begun is moved to the doubtful ones. Every doubtful
// request the user has not yet been told about is returned, once, to be told about and never run.
func (s *HeldStore) Recover() (unstarted, doubtful []Held) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	var still []Held
	changed := false
	for _, h := range s.running {
		if h.Started {
			h.At = s.now()
			s.doubtful = append(s.doubtful, h)
			changed = true
			continue
		}
		unstarted = append(unstarted, h)
		still = append(still, h) // stays running until it is finished: another stop must not lose it
	}
	s.running = still
	for i := range s.doubtful {
		if !s.doubtful[i].Told {
			s.doubtful[i].Told = true
			doubtful = append(doubtful, s.doubtful[i])
			changed = true
		}
	}
	if changed {
		s.save()
	}
	return unstarted, doubtful
}

// DoubtfulFor lists a chat's allowed requests that may or may not have taken effect, so the agent can be told not to
// repeat them.
func (s *HeldStore) DoubtfulFor(chat int64) []Held {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.pruneLocked()
	var out []Held
	for _, h := range s.doubtful {
		if h.Chat == chat {
			out = append(out, h)
		}
	}
	return out
}

// Settle forgets a doubtful request once the user has said it is settled (it did happen, or it did not and they chose
// to do it again).
func (s *HeldStore) Settle(chat int64, tool, args string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	keep := s.doubtful[:0]
	for _, h := range s.doubtful {
		if !(h.Chat == chat && h.Tool == tool && h.Args == args) {
			keep = append(keep, h)
		}
	}
	if len(keep) != len(s.doubtful) {
		s.doubtful = keep
		s.save()
	}
}
