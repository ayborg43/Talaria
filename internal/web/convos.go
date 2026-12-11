package web

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"talaria/internal/export"
	"talaria/internal/provider"
)

// Limits: a stored conversation keeps the last of each, and the shelf keeps
// the newest hundred conversations.
const (
	maxConvoMessages = 400
	maxConvos        = 100
)

// Convo is one conversation the page can go back to: what it looked like,
// what the agent had been told, and when it was last touched.
type Convo struct {
	ID       string `json:"id"`
	Title    string `json:"title,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	// ArchivedAt is when it was archived, and AutoArchived says the sweep did it (for age), not the person: only such a
	// conversation is ever deleted by the sweep, and restoring it clears the mark.
	ArchivedAt   time.Time `json:"archived_at,omitzero"`
	AutoArchived bool      `json:"auto_archived,omitempty"`
	// Parent is the conversation this one was opened beside: a side chat, for
	// a tangent that should not crowd the conversation it came from.
	Parent string `json:"parent,omitempty"`
	// A channel is a conversation kept for one piece of work: Purpose says what it is for, Icon is an emoji or a
	// couple of letters, and Color one of the names in ChannelColors.
	Purpose string `json:"purpose,omitempty"`
	// Agent is the named agent (see package persona) this conversation is with, by its id.
	Agent     string    `json:"agent,omitempty"`
	Icon      string    `json:"icon,omitempty"`
	Color     string    `json:"color,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	// Count is how many messages it shows, kept with the list so the list need not read the conversation.
	Count      int                `json:"count,omitempty"`
	Display    []*Message         `json:"display,omitempty"`
	Transcript []provider.Message `json:"transcript,omitempty"`
}

// convoBody is what one conversation holds, kept in a file of its own.
type convoBody struct {
	Display    []*Message         `json:"display,omitempty"`
	Transcript []provider.Message `json:"transcript,omitempty"`
}

// ConvoMeta is a conversation as the list shows it: never its contents.
type ConvoMeta struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Archived bool   `json:"archived,omitempty"`
	// Main marks the one conversation that is always there: listed first,
	// never archived and never dropped to make room. Side names the
	// conversation a side chat was opened beside.
	Main     bool      `json:"main,omitempty"`
	Side     string    `json:"side,omitempty"`
	Purpose  string    `json:"purpose,omitempty"`
	Agent    string    `json:"agent,omitempty"`
	Icon     string    `json:"icon,omitempty"`
	Color    string    `json:"color,omitempty"`
	Updated  time.Time `json:"updated_at"`
	Messages int       `json:"messages"`
	Active   bool      `json:"active"`
}

// Convos keeps every conversation of the web chat, newest first, readable by the owner only: transcripts can hold
// secrets the model was given. The list (names, dates, marks) is in one small file and kept in memory; what each
// conversation holds is in a file of its own beside it, read only when it is opened or exported, and written only when
// it changed. (All of it used to be held in memory and written to one file, whole, two seconds after every change.)
// Everything is safe for use from many goroutines.
type Convos struct {
	path string
	dir  string // where each conversation's own file is; "" keeps them in memory (no path)

	mu      sync.Mutex
	items   map[string]*Convo // the list: never what a conversation holds
	order   []string          // newest first
	active  string
	main    string
	seq     int64
	mem     map[string]*convoBody // what conversations hold, when there is no file
	written map[string][32]byte   // what each conversation's file was last written with, so an unchanged one is not written again
}

// OpenConvos reads the kept conversations, or starts empty when there are none.
func OpenConvos(path string) (*Convos, error) {
	c := &Convos{path: path, items: map[string]*Convo{}, mem: map[string]*convoBody{}, written: map[string][32]byte{}}
	if path == "" {
		return c, nil
	}
	c.dir = strings.TrimSuffix(path, filepath.Ext(path))
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return nil, err
	}
	var f struct {
		Active string   `json:"active"`
		Main   string   `json:"main"`
		Convos []*Convo `json:"convos"`
		Seq    int64    `json:"seq"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("conversations file is not JSON: %w", err)
	}
	moved := false
	for _, cv := range f.Convos {
		if cv == nil || cv.ID == "" || !safeID(cv.ID) {
			continue
		}
		if len(cv.Display) > 0 || len(cv.Transcript) > 0 { // a file from before conversations had their own: moved out
			cv.Count = len(cv.Display)
			if err := c.writeBody(cv.ID, &convoBody{cv.Display, cv.Transcript}); err != nil {
				return nil, fmt.Errorf("moving a conversation to its own file: %w", err)
			}
			cv.Display, cv.Transcript, moved = nil, nil, true
		}
		c.items[cv.ID] = cv
		c.order = append(c.order, cv.ID)
	}
	c.active = f.Active
	if _, ok := c.items[c.active]; !ok {
		c.active = ""
	}
	if c.active == "" && len(c.order) > 0 {
		c.active = c.order[0]
	}
	c.seq = f.Seq
	if c.seq == 0 {
		c.seq = int64(len(c.order))
	}
	c.sortLocked()
	c.main = f.Main
	c.ensureMainLocked()
	if moved {
		c.saveLocked() // the list, now without what the conversations hold
	}
	return c, nil
}

// safeID is a conversation id fit to name a file: the store makes them as c1, c2 and so on.
func safeID(id string) bool {
	if id == "" || len(id) > 40 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func (c *Convos) bodyPath(id string) string { return filepath.Join(c.dir, id+".json") }

// readBody is what one conversation holds; an empty one when it holds nothing yet.
func (c *Convos) readBody(id string) *convoBody {
	if c.dir == "" {
		if b := c.mem[id]; b != nil {
			return b
		}
		return &convoBody{}
	}
	raw, err := os.ReadFile(c.bodyPath(id))
	if err != nil {
		return &convoBody{}
	}
	var b convoBody
	if json.Unmarshal(raw, &b) != nil {
		return &convoBody{}
	}
	return &b
}

// writeBody keeps what one conversation holds, unless it is what was written last.
func (c *Convos) writeBody(id string, b *convoBody) error {
	if c.dir == "" {
		c.mem[id] = b
		return nil
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if c.written[id] == sum {
		return nil
	}
	if err := writeFile(c.bodyPath(id), raw); err != nil {
		return err
	}
	c.written[id] = sum
	return nil
}

// dropBody forgets what a removed conversation held.
func (c *Convos) dropBody(id string) {
	delete(c.mem, id)
	delete(c.written, id)
	if c.dir != "" {
		os.Remove(c.bodyPath(id))
	}
}

func (c *Convos) sortLocked() {
	ordered := make([]string, 0, len(c.order))
	seen := map[string]bool{}
	for _, id := range c.order {
		if _, ok := c.items[id]; ok && !seen[id] {
			seen[id] = true
			ordered = append(ordered, id)
		}
	}
	for id := range c.items {
		if !seen[id] {
			ordered = append(ordered, id)
		}
	}
	c.order = ordered
}

// List names every kept conversation that is not archived, newest first,
// without their contents. The open one is listed even if archived, so the
// page never shows a conversation its list denies exists.
func (c *Convos) List() []ConvoMeta { return c.list(false) }

// ListArchived names the archived conversations, newest first.
func (c *Convos) ListArchived() []ConvoMeta { return c.list(true) }

// ensureMainLocked keeps the main conversation real: when none is named, or
// the named one is gone, the one that has been there longest takes its place.
func (c *Convos) ensureMainLocked() {
	if _, ok := c.items[c.main]; ok {
		return
	}
	c.main = ""
	for i := len(c.order) - 1; i >= 0; i-- { // newest first, so the last is the oldest
		if cv := c.items[c.order[i]]; cv != nil && cv.Parent == "" && !cv.Archived {
			c.main = cv.ID
			return
		}
	}
	if len(c.order) > 0 {
		c.main = c.order[len(c.order)-1]
	}
}

// MainID is the conversation that is always there.
func (c *Convos) MainID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.main
}

// SetMain makes a kept conversation the main one. It stops being a side chat
// or an archived one: the main conversation is neither.
func (c *Convos) SetMain(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, ok := c.items[id]
	if !ok {
		return errUnknownConversation
	}
	cv.Parent, cv.Archived = "", false
	c.main = id
	c.saveLocked()
	return nil
}

// NewSide starts a blank conversation beside the open one and shows it. The
// open one is already kept, and stays exactly as it was.
func (c *Convos) NewSide() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	parent := c.active
	if p := c.items[parent]; p != nil && p.Parent != "" {
		parent = p.Parent // a side chat of a side chat hangs from the same conversation
	}
	c.seq++
	id := fmt.Sprintf("c%d", c.seq)
	c.items[id] = &Convo{ID: id, Parent: parent, UpdatedAt: time.Now()}
	c.order = append([]string{id}, c.order...)
	c.active = id
	c.trimLocked()
	c.saveLocked()
	return id
}

// ChannelColors are the colours a channel may wear: names, never CSS, so a colour can only be one of these.
var ChannelColors = []string{"brass", "info", "ok", "coral", "plum", "slate"}

// NewChannel starts a blank conversation kept for one piece of work and shows it. It is listed like any other,
// with its icon and colour and what it is for.
func (c *Convos) NewChannel(name, icon, color, purpose string) (string, error) {
	name, icon, purpose = strings.Join(strings.Fields(name), " "), strings.Join(strings.Fields(icon), " "), strings.Join(strings.Fields(purpose), " ")
	switch {
	case name == "":
		return "", fmt.Errorf("give the channel a name")
	case len([]rune(name)) > 40:
		return "", fmt.Errorf("the name is longer than 40 characters")
	case len([]rune(icon)) > 8:
		return "", fmt.Errorf("the icon is one emoji or a couple of letters")
	case len([]rune(purpose)) > 240:
		return "", fmt.Errorf("what it is for is longer than 240 characters")
	}
	if color == "" {
		color = ChannelColors[0]
	}
	known := false
	for _, k := range ChannelColors {
		known = known || k == color
	}
	if !known {
		return "", fmt.Errorf("the colour is one of: %s", strings.Join(ChannelColors, ", "))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	id := fmt.Sprintf("c%d", c.seq)
	c.items[id] = &Convo{ID: id, Title: name, Purpose: purpose, Icon: icon, Color: color, UpdatedAt: time.Now()}
	c.order = append([]string{id}, c.order...)
	c.active = id
	c.ensureMainLocked()
	c.trimLocked()
	c.saveLocked()
	return id, nil
}

// NewAgentChat starts a blank conversation with a named agent, shown like a channel with the agent's name and icon.
func (c *Convos) NewAgentChat(agentID, name, icon, color, purpose string) (string, error) {
	id, err := c.NewChannel(name, icon, color, purpose)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cv := c.items[id]; cv != nil {
		cv.Agent = agentID
		c.saveLocked()
	}
	return id, nil
}

// ActiveAgent is the id of the named agent the open conversation is with, or "".
func (c *Convos) ActiveAgent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cv := c.items[c.active]; cv != nil {
		return cv.Agent
	}
	return ""
}

// ForgetAgent turns the conversations with a removed agent into ordinary ones.
func (c *Convos) ForgetAgent(agentID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := false
	for _, cv := range c.items {
		if cv.Agent == agentID {
			cv.Agent, changed = "", true
		}
	}
	if changed {
		c.saveLocked()
	}
}

// ActiveChannel describes the open conversation if it is a channel, for the page to name it.
func (c *Convos) ActiveChannel() (title, icon, color, purpose string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv := c.items[c.active]
	if cv == nil || cv.Color == "" {
		return "", "", "", "", false
	}
	return cv.Title, cv.Icon, cv.Color, cv.Purpose, true
}

// SideOf names the conversation the open one was opened beside, or "" when
// the open one is not a side chat.
func (c *Convos) SideOf() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv := c.items[c.active]
	if cv == nil {
		return ""
	}
	if _, ok := c.items[cv.Parent]; !ok {
		return ""
	}
	return c.titleLocked(cv.Parent)
}

func (c *Convos) titleLocked(id string) string {
	if cv := c.items[id]; cv != nil && cv.Title != "" {
		return cv.Title
	}
	return "New chat"
}

func (c *Convos) list(archived bool) []ConvoMeta {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ConvoMeta, 0, len(c.order))
	for _, id := range c.order { // newest first; the page puts the main one at the top
		cv := c.items[id]
		if cv == nil {
			continue
		}
		if cv.Archived != archived && id != c.active {
			continue
		}
		if archived && !cv.Archived {
			continue
		}
		title := cv.Title
		if title == "" {
			title = "New chat"
		}
		meta := ConvoMeta{ID: id, Title: title, Archived: cv.Archived, Main: id == c.main, Updated: cv.UpdatedAt, Messages: cv.Count, Active: id == c.active,
			Purpose: cv.Purpose, Agent: cv.Agent, Icon: cv.Icon, Color: cv.Color}
		if _, ok := c.items[cv.Parent]; ok {
			meta.Side = c.titleLocked(cv.Parent)
		}
		out = append(out, meta)
	}
	return out
}

// Rename gives a conversation the user's own name. It sticks: the automatic
// title is only ever filled in while a conversation has no name at all.
func (c *Convos) Rename(id, title string) error {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return fmt.Errorf("give the conversation a name")
	}
	if r := []rune(title); len(r) > 80 {
		title = string(r[:80])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, ok := c.items[id]
	if !ok {
		return errUnknownConversation
	}
	cv.Title = title
	c.saveLocked()
	return nil
}

// SetArchived shelves a conversation, or brings it back. Nothing is deleted.
func (c *Convos) SetArchived(id string, archived bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, ok := c.items[id]
	if !ok {
		return errUnknownConversation
	}
	if archived && id == c.main {
		return errorString("the main conversation stays: make another one main first, or start a side chat")
	}
	cv.Archived = archived
	cv.AutoArchived = false // a person's choice, either way: the sweep never deletes it
	if archived {
		cv.ArchivedAt = time.Now()
	} else {
		cv.ArchivedAt = time.Time{}
	}
	c.saveLocked()
	return nil
}

// SweepResult says what a sweep did, or with dry set what it would do.
type SweepResult struct {
	Archived int `json:"archived"`
	Deleted  int `json:"deleted"`
}

// Sweep archives conversations nobody has touched since archiveBefore and deletes those the sweep archived before
// deleteBefore. A zero time turns that half off. It never touches the main conversation, the open one, a channel or a
// conversation with a named agent (those are kept on purpose), and a conversation the person archived is never deleted.
// With dry set it only counts.
func (c *Convos) Sweep(archiveBefore, deleteBefore time.Time, dry bool) SweepResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	var res SweepResult
	var drop []string
	for _, id := range c.order {
		cv := c.items[id]
		if cv == nil || id == c.main || id == c.active {
			continue
		}
		switch {
		case cv.Archived && cv.AutoArchived && !deleteBefore.IsZero() && !cv.ArchivedAt.IsZero() && cv.ArchivedAt.Before(deleteBefore):
			drop = append(drop, id)
		case !cv.Archived && !archiveBefore.IsZero() && cv.Purpose == "" && cv.Agent == "" && !cv.UpdatedAt.IsZero() && cv.UpdatedAt.Before(archiveBefore):
			res.Archived++
			if !dry {
				cv.Archived, cv.AutoArchived, cv.ArchivedAt = true, true, time.Now()
			}
		}
	}
	res.Deleted = len(drop)
	if !dry {
		for _, id := range drop {
			delete(c.items, id)
			c.order = without(c.order, id)
			c.dropBody(id)
		}
		if res.Archived+res.Deleted > 0 {
			c.saveLocked()
		}
	}
	return res
}

// Delete removes a conversation for good, archived or not. The main
// conversation stays. It reports whether the removed one was the open one, in
// which case the caller shows another.
func (c *Convos) Delete(id string) (wasActive bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[id]; !ok {
		return false, errUnknownConversation
	}
	if id == c.main {
		return false, errorString("the main conversation stays: make another one main first, then delete this one")
	}
	delete(c.items, id)
	c.order = without(c.order, id)
	c.dropBody(id)
	if wasActive = id == c.active; wasActive {
		c.active = c.main
	}
	c.saveLocked()
	return wasActive, nil
}

// ActiveID is the conversation the page shows.
func (c *Convos) ActiveID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active
}

// Get returns a copy of one conversation for loading into the page and the agent.
func (c *Convos) Get(id string) (*Convo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, ok := c.items[id]
	if !ok {
		return nil, false
	}
	return c.withBodyLocked(cv), true
}

// withBodyLocked is a copy of a conversation with what it holds, read from its file.
func (c *Convos) withBodyLocked(cv *Convo) *Convo {
	out := *cv
	b := c.readBody(cv.ID)
	out.Display = append([]*Message(nil), b.Display...)
	out.Transcript = append([]provider.Message(nil), b.Transcript...)
	return &out
}

// New starts a blank conversation and shows it: whatever was open is already
// kept, because every change to it was saved when it happened.
func (c *Convos) New() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	id := fmt.Sprintf("c%d", c.seq)
	c.items[id] = &Convo{ID: id, UpdatedAt: time.Now()}
	c.order = append([]string{id}, c.order...)
	c.active = id
	c.ensureMainLocked()
	c.trimLocked()
	c.saveLocked()
	return id
}

// Open shows a kept conversation.
func (c *Convos) Open(id string) (*Convo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, ok := c.items[id]
	if !ok {
		return nil, false
	}
	c.active = id
	c.order = append([]string{id}, without(c.order, id)...)
	c.saveLocked()
	return c.withBodyLocked(cv), true
}

// Save keeps what the open conversation looks like and what its agent knows.
// The title comes from its first user message, so a conversation names
// itself after what started it.
func (c *Convos) Save(id string, display []*Message, transcript []provider.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, ok := c.items[id]
	if !ok {
		return
	}
	d := append([]*Message(nil), display...)
	if len(d) > maxConvoMessages {
		d = d[len(d)-maxConvoMessages:]
	}
	t := append([]provider.Message(nil), transcript...)
	if len(t) > maxConvoMessages {
		t = t[len(t)-maxConvoMessages:]
	}
	if err := c.writeBody(id, &convoBody{d, t}); err != nil {
		return // kept as it was: the next save tries again
	}
	cv.Count = len(d)
	if cv.Title == "" {
		for _, m := range d {
			if m.Role == "user" && strings.TrimSpace(m.Text) != "" {
				cv.Title = tidyTitle(m.Text)
				break
			}
		}
	}
	cv.UpdatedAt = time.Now()
	c.order = append([]string{id}, without(c.order, id)...)
	c.saveLocked()
}

func without(ids []string, drop string) []string {
	out := ids[:0]
	for _, id := range ids {
		if id != drop {
			out = append(out, id)
		}
	}
	return out
}

func (c *Convos) trimLocked() {
	for len(c.order) > maxConvos {
		// The oldest goes, but never the open conversation or the main one.
		drop := -1
		for i := len(c.order) - 1; i >= 0; i-- {
			if id := c.order[i]; id != c.active && id != c.main {
				drop = i
				break
			}
		}
		if drop < 0 {
			break
		}
		delete(c.items, c.order[drop])
		c.dropBody(c.order[drop])
		c.order = append(c.order[:drop], c.order[drop+1:]...)
	}
}

func (c *Convos) saveLocked() {
	if c.path == "" {
		return
	}
	ordered := make([]*Convo, 0, len(c.order))
	for _, id := range c.order {
		ordered = append(ordered, c.items[id])
	}
	raw, err := json.Marshal(struct {
		Active string   `json:"active"`
		Main   string   `json:"main,omitempty"`
		Convos []*Convo `json:"convos"`
		Seq    int64    `json:"seq"`
	}{c.active, c.main, ordered, c.seq})
	if err != nil {
		return
	}
	_ = writeFile(c.path, raw)
}

// tidyTitle names a conversation after the message that started it.
func tidyTitle(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if r := []rune(t); len(r) > 48 {
		t = string(r[:48]) + "…"
	}
	if t == "" {
		return "New chat"
	}
	return t
}

// Sources is every kept conversation with its transcript, newest first, for an export. They are copies.
func (c *Convos) Sources() []export.Source {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]export.Source, 0, len(c.order))
	for _, id := range c.order {
		cv := c.items[id]
		if cv == nil {
			continue
		}
		out = append(out, export.Source{ID: cv.ID, Title: cv.Title, Agent: cv.Agent, Archived: cv.Archived, Updated: cv.UpdatedAt,
			Transcript: c.readBody(id).Transcript})
	}
	return out
}
