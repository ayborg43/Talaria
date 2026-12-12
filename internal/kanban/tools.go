package kanban

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"talaria/internal/tool"
)

// Binding says whose board the tools work on, and what they can reach beyond it.
type Binding struct {
	Store   *Store
	Gateway string
	ChatID  int64
	// Agents lists the names of the user's saved agents, for choosing who does a card.
	Agents func() []string
	// Kick starts what can be started now. Nil leaves that to the scheduler's next look.
	Kick func()
	// Stop asks for a running card's task to be cancelled, and reports whether it was.
	Stop func(job string) bool
	// Create offers the tools that change the board. A background task or a scheduled job only reads it: work that
	// is itself started from a card must not be able to start more.
	Create bool
	// Projects finds a project's board by the project's name or id, so the person's own chat can put cards there for
	// the project's staff, who are not saved agents and so cannot do cards on this board. Nil offers none.
	Projects func(name string) (Board, error)
	// ProjectNames lists the projects Projects can find, for the tools' help.
	ProjectNames func() []string

	// Holds says why a board's Ready cards have not started (see Dispatcher.Holds), for any board these tools reach.
	// Nil says nothing of it.
	Holds func(gateway string, chatID int64, cards []Card) map[string]string

	// Card is the card the agent is doing, when it is a card's task on this board: it is given card_handoff, to pass
	// follow-up work to another agent. "" offers none.
	Card string

	project string // the project whose board this is, when retargeted by on
}

// Handoff limits: how many cards one card may hand on, and how long a line of handed-on cards may grow.
const (
	MaxHandoffs     = 3
	MaxHandoffDepth = 5
)

// handOff makes a follow-up card for another agent: it runs after the card being done, and is handed its report. It
// waits in Backlog unless the person let that card hand on work, and it never may use tools that normally ask first.
func (b Binding) handOff(to, title, detail string) (string, error) {
	saved := b.agents()
	if strings.TrimSpace(to) == "" {
		return "", errors.New("say which agent: to")
	}
	if err := ValidAgent(to, saved); err != nil {
		return "", err
	}
	to = CanonicalAgent(to, saved)
	cards, err := b.Store.Board(b.Gateway, b.ChatID)
	if err != nil {
		return "", err
	}
	here, ok := cards[b.Card]
	if !ok {
		return "", errors.New("the card you are doing is no longer on the board")
	}
	n := 0
	for _, c := range cards {
		if c.From == here.ID {
			n++
		}
	}
	if n >= MaxHandoffs {
		return "", fmt.Errorf("this card has handed on %d cards already, the most", MaxHandoffs)
	}
	depth := 1
	for c, seen := here, map[string]bool{here.ID: true}; c.From != "" && depth <= MaxHandoffDepth; depth++ {
		next, ok := cards[c.From]
		if !ok || seen[next.ID] {
			break
		}
		seen[next.ID], c = true, next
	}
	if depth >= MaxHandoffDepth {
		return "", fmt.Errorf("this card is already %d handoffs down a line of work: say what is left in your report instead", depth-1)
	}
	col := Backlog
	if here.AllowHandoff {
		col = Ready
	}
	by := here.Agent
	if by == "" {
		by = Main
	}
	c, err := b.Store.Add(b.Gateway, b.ChatID, Card{Title: title, Body: detail, Column: col, Agent: to, After: []string{here.ID},
		AllowHandoff: here.AllowHandoff, By: by, From: here.ID})
	if err != nil {
		return "", err
	}
	if col == Ready {
		if b.Kick != nil {
			b.Kick()
		}
		return fmt.Sprintf("handed to %s as card %s: it starts after this card finishes and is given what you report", to, c.ID), nil
	}
	return fmt.Sprintf("handed to %s as card %s: it waits in the backlog for the person to start it, then runs after this card and is given what you report", to, c.ID), nil
}

// Board is a project's board, as Binding.Projects finds it.
type Board struct {
	Gateway string
	ChatID  int64
	Name    string
	Agents  []string // the project's staff
	Kick    func()
	Stop    func(job string) bool
}

// on is the binding a call works on: this chat's board, or the project's board the call names.
func (b Binding) on(raw json.RawMessage) (Binding, error) {
	var a struct{ Project string }
	json.Unmarshal(raw, &a)
	name := strings.TrimSpace(a.Project)
	if name == "" {
		return b, nil
	}
	if b.Projects == nil {
		return b, errors.New("a project's board cannot be reached from here: leave project out")
	}
	t, err := b.Projects(name)
	if err != nil {
		return b, err
	}
	staff := t.Agents
	return Binding{Store: b.Store, Gateway: t.Gateway, ChatID: t.ChatID, Agents: func() []string { return staff },
		Kick: t.Kick, Stop: t.Stop, Create: b.Create, Holds: b.Holds, project: t.Name}, nil
}

// validAgent is ValidAgent, saying which board the names come from.
func (b Binding) validAgent(name string, saved []string) error {
	if b.project != "" {
		if strings.TrimSpace(name) == "" || strings.EqualFold(strings.TrimSpace(name), Main) {
			return nil
		}
		for _, s := range saved {
			if strings.EqualFold(s, strings.TrimSpace(name)) {
				return nil
			}
		}
		if len(saved) == 0 {
			return fmt.Errorf("project %q has no staff yet, so use %q for Talaria itself", b.project, Main)
		}
		return fmt.Errorf("project %q has no staff member called %q: choose one of %s, or %q for Talaria itself", b.project, name, strings.Join(saved, ", "), Main)
	}
	err := ValidAgent(name, saved)
	if err != nil && b.Projects != nil && b.ProjectNames != nil && len(b.ProjectNames()) > 0 {
		return fmt.Errorf("%w. If %q is on a project's staff, give project too, to put the card on that project's board", err, strings.TrimSpace(name))
	}
	return err
}

// where says, for an approval, which board a call works on.
func (b Binding) where() string {
	if b.project == "" {
		return ""
	}
	return fmt.Sprintf(" of project %q", b.project)
}

// runOn wraps a tool's parts so each works on the board its call names.
func (b Binding) runOn(f func(Binding, context.Context, json.RawMessage) (string, error)) func(context.Context, json.RawMessage) (string, error) {
	return func(ctx context.Context, raw json.RawMessage) (string, error) {
		t, err := b.on(raw)
		if err != nil {
			return "", err
		}
		return f(t, ctx, raw)
	}
}

func (b Binding) agents() []string {
	if b.Agents == nil {
		return nil
	}
	return b.Agents()
}

// ValidAgent says whether name can do a card: nobody yet, Talaria itself, or one of the saved agents.
func ValidAgent(name string, saved []string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, Main) {
		return nil
	}
	for _, s := range saved {
		if strings.EqualFold(s, name) {
			return nil
		}
	}
	if len(saved) == 0 {
		return fmt.Errorf("there is no saved agent called %q: none are set up, so use %q for Talaria itself", name, Main)
	}
	return fmt.Errorf("there is no saved agent called %q: choose one of %s, or %q for Talaria itself", name, strings.Join(saved, ", "), Main)
}

// CanonicalAgent is a saved agent's name as it was saved, whatever case it was asked for in.
func CanonicalAgent(name string, saved []string) string {
	name = strings.TrimSpace(name)
	if strings.EqualFold(name, Main) {
		return Main
	}
	for _, s := range saved {
		if strings.EqualFold(s, name) {
			return s
		}
	}
	return name
}

// RegisterTools adds the board's tools for one chat.
func RegisterTools(r *tool.Registry, b Binding) {
	// The person's own chat may work on a project's board too, where the project's staff do the cards.
	projectProp, projectNote := "", ""
	if b.Projects != nil {
		help := "a project's name or id: work on that project's board, where its staff (not saved agents) do the cards. Left out, this chat's own board"
		if b.ProjectNames != nil {
			if names := b.ProjectNames(); len(names) > 0 {
				help += ". Projects: " + strings.Join(names, ", ")
			}
		}
		h, _ := json.Marshal(help)
		projectProp = `,"project":{"type":"string","description":` + string(h) + `}`
		projectNote = " To give a card to a project's staff member, name the project: each project has its own board."
	}
	if b.Card != "" {
		r.Register(tool.Tool{
			Name: "card_handoff",
			Description: fmt.Sprintf("Hand a follow-up piece of work to another of the person's agents (or %q) as a new card on the board. It runs after "+
				"the card you are doing finishes and is given what you report. It waits in the backlog for the person unless they let this card "+
				"hand on work. At most %d per card. The detail must say everything the agent doing it needs: it remembers no chat.", Main, MaxHandoffs),
			Schema: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string","description":"the agent's name"},"title":{"type":"string"},` +
				`"detail":{"type":"string","description":"everything the agent doing it needs to know"}},"required":["to","title","detail"]}`),
			Run: func(_ context.Context, raw json.RawMessage) (string, error) {
				var a struct{ To, Title, Detail string }
				if err := json.Unmarshal(raw, &a); err != nil {
					return "", err
				}
				return b.handOff(a.To, a.Title, a.Detail)
			},
		})
	}
	r.Register(tool.Tool{
		Name:        "kanban_list",
		Description: "Show the user's board: cards in Backlog, Ready, Running, Review and Done, each with its id, agent, the cards it runs after and, for a finished one, what it reported. Use it before adding a card, so the same job is not put on twice.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"column":{"type":"string","enum":["backlog","ready","running","review","done"],"description":"only this column"}` + projectProp + `}}`),
		Parallel:    true,
		Run:         b.runOn(Binding.list),
	})
	if !b.Create {
		return
	}
	agentHelp := "who does it: the name of one of the user's saved agents, or \"main\" for Talaria itself. Left out, the card waits for the user to pick"
	if names := b.agents(); len(names) > 0 {
		agentHelp += ". Saved agents: " + strings.Join(names, ", ")
	}
	helpJSON, _ := json.Marshal(agentHelp) // it holds quotation marks, so it must be written as a JSON string, not pasted in
	moveHelpJSON, _ := json.Marshal(agentHelp + "; only when moving to ready")
	r.Register(tool.Tool{
		Name: "kanban_add",
		Description: "Put a card on the user's board: a piece of work to do. It goes to Backlog unless you say \"ready\", and it does nothing there. " +
			"A card in Ready with an agent starts as a background task at once (or when there is room), so put it in Ready only when the user has asked for the work to start; you are asked first. " +
			"The card has no memory of this conversation, so write the title and body so that whoever does it can do it alone. " +
			"allow_risky lets that task use tools that normally ask first (a task cannot ask anyone), so set it only when the work truly needs them. " +
			"To pass work from one agent to the next, give after: the ids of cards that must finish first. The card then waits in Ready until they have, and its task is handed what they reported; if one of them fails, this one does not start. " +
			"Moving the last card of such a chain to Ready also moves the Backlog cards it runs after, so one move starts the chain." + projectNote,
		Schema: json.RawMessage(`{"type":"object","properties":{
			"title":{"type":"string","description":"a short name, at most 120 characters"},
			"body":{"type":"string","description":"the detail: complete and self-contained"},
			"column":{"type":"string","enum":["backlog","ready"]},
			"agent":{"type":"string","description":` + string(helpJSON) + `},
			"allow_risky":{"type":"boolean"},
			"after":{"type":"array","items":{"type":"string"},"maxItems":5,"description":"ids of cards on this board that must finish first; their reports are handed to this card's task"}` + projectProp + `},
			"required":["title"]}`),
		NeedsApprovalFor: func(raw json.RawMessage) bool {
			var a struct {
				Column     string
				AllowRisky bool `json:"allow_risky"`
			}
			json.Unmarshal(raw, &a)
			return strings.EqualFold(a.Column, Ready) || a.AllowRisky
		},
		Describe: func(raw json.RawMessage) string {
			var a struct {
				Title, Column, Agent string
				After                []string
			}
			json.Unmarshal(raw, &a)
			t, _ := b.on(raw)
			if strings.EqualFold(a.Column, Ready) {
				d := fmt.Sprintf("put %q on the board%s as Ready, so it starts as a task (agent: %s)", a.Title, t.where(), orNobody(a.Agent))
				if len(a.After) > 0 {
					d += t.afterNote(a.After)
				}
				return d
			}
			return fmt.Sprintf("put %q on the board%s", a.Title, t.where())
		},
		Run: b.runOn(Binding.add),
	})
	r.Register(tool.Tool{
		Name: "kanban_move",
		Description: "Move a card to another column: backlog, ready, review or done. Moving it to Ready starts it as a background task if it has an agent (give one here if it has none); you are asked first. " +
			"A card moves to Running and on to Review by itself. Moving a running card stops its task. Moving a finished card back to Ready runs it again.",
		Schema: json.RawMessage(`{"type":"object","properties":{
			"id":{"type":"string"},
			"column":{"type":"string","enum":["backlog","ready","review","done"]},
			"agent":{"type":"string","description":` + string(moveHelpJSON) + `},
			"allow_risky":{"type":"boolean","description":"only when moving to ready"}` + projectProp + `},
			"required":["id","column"]}`),
		NeedsApprovalFor: func(raw json.RawMessage) bool {
			var a struct {
				ID, Column string
				AllowRisky bool `json:"allow_risky"`
			}
			json.Unmarshal(raw, &a)
			if strings.EqualFold(a.Column, Ready) || a.AllowRisky {
				return true
			}
			t, _ := b.on(raw)
			c, err := t.Store.Get(t.Gateway, t.ChatID, a.ID)
			return err == nil && c.Column == Running // stopping work asks, as task_cancel does
		},
		Describe: func(raw json.RawMessage) string {
			var a struct{ ID, Column, Agent string }
			json.Unmarshal(raw, &a)
			b, _ := b.on(raw)
			title := a.ID
			if c, err := b.Store.Get(b.Gateway, b.ChatID, a.ID); err == nil {
				title = fmt.Sprintf("%q", c.Title) + b.where()
				if c.Column == Running {
					return "stop " + title + ", which is running"
				}
			}
			if strings.EqualFold(a.Column, Ready) {
				d := fmt.Sprintf("move %s to Ready, so it starts as a task", title)
				if c, err := b.Store.Get(b.Gateway, b.ChatID, a.ID); err == nil && len(c.After) > 0 {
					d += b.afterNote(c.After)
					if cards, err := b.Store.Board(b.Gateway, b.ChatID); err == nil {
						if ahead := BacklogAhead(c, cards); len(ahead) > 0 {
							d += fmt.Sprintf("; this also moves %s from Backlog to Ready, as this card runs after it", titles(ahead))
						}
					}
				}
				return d
			}
			return fmt.Sprintf("move %s to %s", title, a.Column)
		},
		Run: b.runOn(Binding.move),
	})
	r.Register(tool.Tool{
		Name:          "kanban_remove",
		Description:   "Take a card off the board for good. A running card cannot be removed: stop it first.",
		Schema:        json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}` + projectProp + `},"required":["id"]}`),
		NeedsApproval: true,
		Risk:          tool.RiskDeletes,
		Run:           b.runOn(Binding.remove),
	})
}

// afterNote says, for an approval, which cards a card waits for.
func (b Binding) afterNote(ids []string) string {
	cards, _ := b.Store.Board(b.Gateway, b.ChatID)
	var names []Card
	for _, id := range ids {
		if c, ok := cards[id]; ok {
			names = append(names, c)
		} else {
			names = append(names, Card{Title: id})
		}
	}
	return ", once " + titles(names) + " has finished, and handed what it reported"
}

func titles(cards []Card) string {
	q := make([]string, len(cards))
	for i, c := range cards {
		q[i] = fmt.Sprintf("%q", c.Title)
	}
	switch len(q) {
	case 1:
		return q[0]
	default:
		return strings.Join(q[:len(q)-1], ", ") + " and " + q[len(q)-1]
	}
}

func orNobody(agent string) string {
	if strings.TrimSpace(agent) == "" {
		return "none picked"
	}
	return agent
}

// Line is one card as one line of text.
func Line(c Card) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s | %s", c.ID, c.Title)
	switch {
	case c.Agent == Main:
		b.WriteString(" | agent: main")
	case c.Agent != "":
		b.WriteString(" | agent: " + c.Agent)
	case c.Column == Ready:
		b.WriteString(" | waiting for an agent to be picked")
	}
	if c.AllowRisky {
		b.WriteString(" | may use risky tools")
	}
	if len(c.After) > 0 {
		b.WriteString(" | runs after: " + strings.Join(c.After, ", "))
	}
	if c.Status != "" {
		b.WriteString(" | " + c.Status)
	}
	return b.String()
}

func (b Binding) list(_ context.Context, raw json.RawMessage) (string, error) {
	var a struct{ Column string }
	json.Unmarshal(raw, &a)
	cards, err := b.Store.List(b.Gateway, b.ChatID)
	if err != nil {
		return "", err
	}
	waits := Waits(cards)
	holds := map[string]string{}
	if b.Holds != nil {
		holds = b.Holds(b.Gateway, b.ChatID, cards)
	}
	want := strings.ToLower(strings.TrimSpace(a.Column))
	if want != "" && !slices.Contains(Columns, want) {
		return "", fmt.Errorf("there is no column %q: use one of %s", want, strings.Join(Columns, ", "))
	}
	var out strings.Builder
	for _, col := range Columns {
		if want != "" && col != want {
			continue
		}
		n := 0
		for _, c := range cards {
			if c.Column != col {
				continue
			}
			if n == 0 {
				fmt.Fprintf(&out, "%s:\n", strings.ToUpper(col[:1])+col[1:])
			}
			n++
			out.WriteString("  " + Line(c) + "\n")
			if w := waits[c.ID]; len(w) > 0 {
				out.WriteString("    waiting for: " + oneLine(strings.Join(w, "; "), 200) + "\n")
			}
			if why := holds[c.ID]; why != "" {
				out.WriteString("    not started yet: " + oneLine(why, 240) + ". It needs no approval: it starts by itself once this changes\n")
			}
			if c.Body != "" && col != Done {
				out.WriteString("    " + oneLine(c.Body, 200) + "\n")
			}
			if c.Result != "" && (col == Review || col == Done) {
				out.WriteString("    reported: " + oneLine(c.Result, 300) + "\n")
			}
		}
	}
	if out.Len() == 0 {
		if want != "" {
			return "no cards in " + want, nil
		}
		return "the board is empty", nil
	}
	return strings.TrimSpace(out.String()), nil
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (b Binding) kick() {
	if b.Kick != nil {
		b.Kick()
	}
}

func (b Binding) add(_ context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Title, Body, Column, Agent string
		AllowRisky                 bool `json:"allow_risky"`
		After                      []string
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	col := strings.ToLower(strings.TrimSpace(a.Column))
	if col != "" && col != Backlog && col != Ready {
		return "", errors.New("a new card goes to backlog or ready")
	}
	saved := b.agents()
	if err := b.validAgent(a.Agent, saved); err != nil {
		return "", err
	}
	c, err := b.Store.Add(b.Gateway, b.ChatID, Card{Title: a.Title, Body: a.Body, Column: col, Agent: CanonicalAgent(a.Agent, saved), AllowRisky: a.AllowRisky, After: a.After})
	if err != nil {
		return "", err
	}
	if c.Column == Ready {
		b.kick()
		return startedNote(b.Store, b, c), nil
	}
	return "added card " + c.ID + " to the backlog" + b.where(), nil
}

func startedNote(s *Store, b Binding, c Card) string {
	if c.Agent == "" {
		return fmt.Sprintf("card %s is Ready, but it has no agent, so nothing starts until one is picked", c.ID)
	}
	if now, err := s.Get(b.Gateway, b.ChatID, c.ID); err == nil && now.Column == Running {
		return fmt.Sprintf("card %s is running as a background task; it moves to Review when the task ends", c.ID)
	}
	if len(c.After) > 0 {
		if cards, err := s.Board(b.Gateway, b.ChatID); err == nil {
			if w := GateOf(c, cards).Waiting; len(w) > 0 {
				return fmt.Sprintf("card %s is Ready; it starts once %s has finished, and is handed what it reported", c.ID, titles(w))
			}
		}
	}
	return fmt.Sprintf("card %s is Ready; it starts as soon as there is room (at most 3 tasks run at once)", c.ID)
}

func (b Binding) move(_ context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		ID, Column, Agent string
		AllowRisky        bool `json:"allow_risky"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.ID) == "" {
		return "", errors.New("a card id is needed")
	}
	col := strings.ToLower(strings.TrimSpace(a.Column))
	cur, err := b.Store.Get(b.Gateway, b.ChatID, a.ID)
	if err != nil {
		return "", err
	}
	if cur.Column == Running { // moving a running card away is stopping it
		if col == Ready || col == Running {
			return "", errors.New("it is already running")
		}
		if b.Stop == nil || cur.Job == "" || !b.Stop(cur.Job) {
			return "", errors.New("its task could not be stopped just now: it may have just finished, or has not started yet; look at the board again")
		}
		return "asked its task to stop; the card moves to Review once it has", nil
	}
	if col == Ready {
		saved := b.agents()
		if err := b.validAgent(a.Agent, saved); err != nil {
			return "", err
		}
		if a.Agent != "" || a.AllowRisky {
			if _, err := b.Store.Edit(b.Gateway, b.ChatID, a.ID, func(c *Card) {
				if a.Agent != "" {
					c.Agent = CanonicalAgent(a.Agent, saved)
				}
				if a.AllowRisky {
					c.AllowRisky = true
				}
			}); err != nil {
				return "", err
			}
		}
	}
	c, err := b.Store.Move(b.Gateway, b.ChatID, a.ID, col)
	if err != nil {
		return "", err
	}
	if c.Column == Ready {
		b.kick()
		return startedNote(b.Store, b, c), nil
	}
	return fmt.Sprintf("moved card %s to %s", c.ID, c.Column), nil
}

func (b Binding) remove(_ context.Context, raw json.RawMessage) (string, error) {
	var a struct{ ID string }
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	if err := b.Store.Delete(b.Gateway, b.ChatID, a.ID); err != nil {
		return "", err
	}
	return "removed", nil
}
