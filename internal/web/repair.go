package web

import (
	"context"
	"time"
)

// repairEvery is how often the notes are tidied: it reads two small files and needs no model, so it can be often.
const repairEvery = time.Hour

// repairNotesLoop lets go of duplicate and stale notes a couple of minutes after start and then every hour, until
// the server stops. It starts with the server's other clock (see sweepChatsLoop) and is a no-op with no notes.
func (s *Server) repairNotesLoop(ctx context.Context) {
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.repairNotes(time.Now())
			t.Reset(repairEvery)
		}
	}
}

// repairNotes runs one repair and says in the log when it let something go; the change list in Settings shows what.
func (s *Server) repairNotes(now time.Time) {
	if s.Notes == nil {
		return
	}
	rep, err := s.Notes.Repair(now)
	if err != nil {
		s.logf("web: tidying the notes: %v", err)
		return
	}
	if rep.Total() > 0 {
		s.logf("web: tidied the notes: %d duplicate and %d stale note(s) let go (Settings → Recently learned can put them back)", rep.Duplicates, rep.Stale)
	}
}
