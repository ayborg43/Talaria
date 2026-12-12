package kanban

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"talaria/internal/cron"
)

// Dispatcher turns Ready cards into background tasks, and keeps Running cards honest about their tasks.
//
// A task started for a card is the ordinary kind (see cron.StartTask): it runs on its own with a copy of the tools, is
// held to the chat's limit of three at a time, and has risky tools refused unless the card was started with
// AllowRisky. A card that finds no room stays Ready and is tried again on the scheduler's next look.
type Dispatcher struct {
	Cards *Store
	Jobs  *cron.Store
	// Known says whether a saved agent of that name exists now for that chat's board (a project's board has its
	// own staff). It is asked at each start, so one removed in the app stops its cards rather than quietly running
	// them as something else.
	Known func(gateway string, chatID int64, name string) bool
	// Held says why an agent's cards wait in Ready (it is paused, or outside its working hours), or "" when they
	// need not. Nil holds none.
	Held func(gateway string, chatID int64, name string) string
	// Room says how many of a chat's cards may run at once, for a chat that sets its own number (a project), and,
	// when that is none (the project is paused or past its budget), why. Nil, or false, leaves only the usual limit
	// of tasks per chat.
	Room func(gateway string, chatID int64) (int, bool, string)
	Logf func(format string, args ...any)

	mu   sync.Mutex
	full map[int64]time.Time // chats whose tasks were all taken at the last try, and when: what else is running there holds their cards
}

// fullFor is how long a chat found full is said to be full, when nothing has been tried since.
const fullFor = 3 * time.Minute

// Holds says, for each Ready card of one chat's board that has someone to do it, why it has not started, when
// something other than the cards it runs after holds it (Waits tells those): its agent is paused or off for the
// day, the project is paused or past its budget, or as much as may run there is running. A card that is missing
// from it starts at the scheduler's next look. cards is the whole board, which says what is running.
func (d *Dispatcher) Holds(gateway string, chatID int64, cards []Card) map[string]string {
	out := map[string]string{}
	if d == nil {
		return out
	}
	running := 0
	for _, c := range cards {
		if c.Column == Running {
			running++
		}
	}
	room, roomed, closed := 0, false, ""
	if d.Room != nil {
		room, roomed, closed = d.Room(gateway, chatID)
	}
	d.mu.Lock()
	busy := !d.full[chatID].IsZero() && time.Since(d.full[chatID]) < fullFor
	d.mu.Unlock()
	for _, c := range cards {
		if c.Column != Ready || c.Agent == "" {
			continue
		}
		why := ""
		if c.Agent != Main && d.Held != nil {
			why = d.Held(gateway, chatID, c.Agent)
		}
		switch {
		case why != "":
		case roomed && room <= 0:
			why = closed
			if why == "" {
				why = "nothing on this board may run just now"
			}
		case roomed && running >= room:
			why = fmt.Sprintf("%d of these cards are running, the most allowed at once; it starts when one finishes", running)
		case busy:
			why = "other work here (planning, a report, a chat answer or another task) has taken every place for a task; it starts when one finishes"
		}
		if why != "" {
			out[c.ID] = why
		}
	}
	return out
}

func (d *Dispatcher) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

// TaskPrompt is what the task is asked: the card as the user wrote it. A task has no memory of any conversation, so
// the card has to say it all. It is written again from the card when the task starts (see Store.TaskPrompt).
func TaskPrompt(c Card) string {
	var b strings.Builder
	b.WriteString("You have been given a card from the user's board to do.\n\nCard: " + c.Title)
	if c.Body != "" {
		b.WriteString("\n\n" + c.Body)
	}
	b.WriteString("\n\nDo the work, then reply with what you did and found, so the user can review it. If you could not finish, say what stopped you.")
	return b.String()
}

// storedPromptMax is the most a task kept by the scheduler may be asked, in bytes (the scheduler's own limit is 4000).
const storedPromptMax = 3900

// taskPrompt is the prompt kept with the task: the card's, with its body shortened to fit what the scheduler keeps. A
// card may hold 4000 characters, which can be far more bytes; the task reads the whole card again when it starts.
func taskPrompt(c Card) string {
	full := TaskPrompt(c)
	if len(full) <= storedPromptMax {
		return full
	}
	over := len(full) - storedPromptMax + len("…")
	body := c.Body
	for len(body) > 0 && over > 0 {
		_, n := utf8.DecodeLastRuneInString(body)
		body, over = body[:len(body)-n], over-n
	}
	c.Body = body + "…"
	return TaskPrompt(c)
}

// Sweep starts what is waiting and settles what has stopped, for one gateway. ctl is that gateway's scheduler, which
// knows what is running. It is safe to call from anywhere, as often as wanted.
func (d *Dispatcher) Sweep(gateway string, ctl cron.Control) {
	if d == nil || d.Cards == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reconcile(gateway)
	cards, err := d.Cards.Dispatchable(gateway)
	if err != nil {
		d.logf("kanban: %v", err)
		return
	}
	running := map[int64]int{} // cards running now, by chat, for chats that set their own room
	if d.Room != nil {
		if rc, err := d.Cards.RunningCards(gateway); err == nil {
			for _, c := range rc {
				running[c.ChatID]++
			}
		}
	}
	full := map[int64]bool{}              // chats that have no room for another task just now
	boards := map[int64]map[string]Card{} // read once a sweep, and only for chats with a card that waits on others
	for _, c := range cards {
		if full[c.ChatID] {
			continue
		}
		if d.Room != nil {
			if room, ok, _ := d.Room(gateway, c.ChatID); ok && running[c.ChatID] >= room {
				full[c.ChatID] = true // it stays Ready: paused, out of budget, or as many running as it allows
				continue
			}
		}
		if c.Agent != Main && (d.Known == nil || !d.Known(gateway, c.ChatID, c.Agent)) {
			d.Cards.Settle(c.ID, StatusFailed, fmt.Sprintf("There is no saved agent called %q any more. Pick another one and move the card to Ready again.", c.Agent))
			continue
		}
		if c.Agent != Main && d.Held != nil && d.Held(gateway, c.ChatID, c.Agent) != "" {
			continue // its agent is paused or off for the day: it waits in Ready
		}
		if len(c.After) > 0 {
			board, ok := boards[c.ChatID]
			if !ok {
				if board, err = d.Cards.Board(gateway, c.ChatID); err != nil {
					d.logf("kanban: %v", err)
					continue
				}
				boards[c.ChatID] = board
			}
			g := GateOf(c, board)
			if g.Broken != nil {
				d.Cards.Settle(c.ID, StatusBlocked, blockedNote(*g.Broken))
				continue
			}
			if len(g.Waiting) > 0 {
				continue // it starts on a later sweep, once they have finished
			}
		}
		claimed, ok, err := d.Cards.Claim(c.ID)
		if err != nil || !ok {
			continue
		}
		job := cron.Job{Name: jobName(claimed.Title), Prompt: taskPrompt(claimed), Gateway: gateway, ChatID: claimed.ChatID,
			AllowRisky: claimed.AllowRisky, Card: claimed.ID}
		if claimed.Agent != Main {
			job.Agent = claimed.Agent
		}
		j, err := cron.StartTask(d.Jobs, ctl, job)
		switch {
		case err == nil:
			if err := d.Cards.Attach(claimed.ID, j.ID); err != nil {
				d.logf("kanban: %v", err)
			}
			running[c.ChatID]++
			delete(d.full, c.ChatID)
		case cron.IsBusy(err):
			d.Cards.Unclaim(claimed.ID)
			full[c.ChatID] = true
			if d.full == nil {
				d.full = map[int64]time.Time{}
			}
			d.full[c.ChatID] = time.Now()
		default:
			d.Cards.Settle(claimed.ID, StatusFailed, "It could not be started: "+err.Error())
		}
	}
}

func blockedNote(o Card) string {
	how := map[string]string{StatusFailed: "failed", StatusCancelled: "was stopped", StatusLost: "was cut off", StatusBlocked: "never started"}[o.Status]
	if how == "" {
		how = "did not finish well"
	}
	return fmt.Sprintf("It did not start: it runs after %q, which %s. Run that one again (or take it out of this card's list), then move this card to Ready.", o.Title, how)
}

func jobName(title string) string {
	if r := []rune(title); len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return title
}

// reconcile settles running cards whose task is gone without having reported: a task removed before it started, or
// cut off by a restart. A card whose task was never made (a crash between the two) goes back to Ready.
func (d *Dispatcher) reconcile(gateway string) {
	running, err := d.Cards.RunningCards(gateway)
	if err != nil || len(running) == 0 {
		return
	}
	jobs := map[string]bool{}
	if list, err := d.Jobs.List(); err == nil {
		for _, j := range list {
			jobs[j.ID] = true
		}
	} else {
		return
	}
	now := d.Cards.now()
	for _, c := range running {
		switch {
		case c.Job == "" && now.Sub(c.Started) > 2*time.Minute:
			d.Cards.Unclaim(c.ID)
		case c.Job != "" && !jobs[c.Job]:
			d.Cards.Settle(c.ID, StatusLost, "Its task ended without a result: it was cancelled before it started, or a restart cut it off. Move the card to Ready to try again.")
		}
	}
}

// Finished is the scheduler's OnFinish for a job: if the job worked on a card, the card follows it.
func (d *Dispatcher) Finished(j cron.Job, status, result string) {
	if d == nil || d.Cards == nil || j.Card == "" {
		return
	}
	st := ""
	switch status {
	case "ok":
		if strings.TrimSpace(result) == "" {
			result = "It finished without a report."
		}
	case "cancelled":
		st, result = StatusCancelled, "It was stopped before it finished."
	case "dropped":
		st, result = StatusLost, "It was dropped before it finished."
	default:
		st = StatusFailed
		if result == "" {
			result = "It failed."
		}
	}
	if _, ok := d.Cards.Finish(j.Card, j.ID, st, result); !ok {
		d.logf("kanban: card %s has no running record of job %s", j.Card, j.ID)
	}
}
