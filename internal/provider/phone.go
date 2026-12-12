package provider

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// TypePhone is the model on the person's own phone: Talaria on the phone runs it (llama.cpp) and answers over the
// phone link. It has no address and no key. It is small, so it is given no tools and answers in plain text.
const TypePhone = "phone"

// PhoneMsg is one turn as the phone's model takes it.
type PhoneMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// PhoneReply is what the phone's model wrote, and what it counted.
type PhoneReply struct {
	Text      string `json:"text"`
	Model     string `json:"model"`
	TokensIn  int    `json:"tokens_in"`
	TokensOut int    `json:"tokens_out"`
	Truncated bool   `json:"truncated"`
}

// PhoneFunc sends a conversation to the linked phone's model. onText, if set, is told each piece as it is written.
type PhoneFunc func(ctx context.Context, msgs []PhoneMsg, maxTokens int, onText func(string)) (PhoneReply, error)

var (
	phoneMu sync.RWMutex
	phoneFn PhoneFunc
)

// SetPhone says how to reach the phone's model. A gateway, which links to the phone, sets it; without it a phone
// profile says there is no phone.
func SetPhone(f PhoneFunc) {
	phoneMu.Lock()
	phoneFn = f
	phoneMu.Unlock()
}

// ErrNoPhone is what a phone profile answers when nothing can reach a phone.
var ErrNoPhone = errors.New("a phone profile only works on a gateway that the phone is linked to (`tal gateway`, with Talaria signed in on the phone)")

// phoneNote tells the small model what it is here for, ahead of whatever system prompt it was given.
const phoneNote = "You are running on the person's phone and cannot use tools or look anything up now. Answer from what is written here, briefly and in plain text."

// Phone is a Provider that asks the phone's model.
type Phone struct {
	MaxTokens int // per reply; 0 means 1024
}

// Chat sends req to the phone. Tools are not offered: what the agent may call is not something a model of this size
// can choose among, so the reply is always text.
func (p *Phone) Chat(ctx context.Context, req Request) (Message, error) {
	phoneMu.RLock()
	f := phoneFn
	phoneMu.RUnlock()
	if f == nil {
		return Message{}, ErrNoPhone
	}
	max := p.MaxTokens
	if max <= 0 {
		max = 1024
	}
	r, err := f(ctx, PhoneMessages(req.Messages), max, req.OnText)
	if err != nil {
		return Message{}, err
	}
	text := strings.TrimSpace(r.Text)
	m := Message{Role: RoleAssistant, Content: text, Usage: Usage{In: r.TokensIn, Out: r.TokensOut}}
	return finalize(m, r.Truncated, req.OnText)
}

// PhoneMessages turns a conversation into the plain turns a small chat template can take: one system message first,
// then user and assistant taking turns. Tool calls and their results become text; pictures become a note.
func PhoneMessages(in []Message) []PhoneMsg {
	var system []string
	system = append(system, phoneNote)
	var out []PhoneMsg
	add := func(role, text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Role == role { // most small templates want the roles to take turns
			out[n-1].Content += "\n\n" + text
			return
		}
		out = append(out, PhoneMsg{Role: role, Content: text})
	}
	for _, m := range in {
		text := m.Content
		if len(m.Images) > 0 {
			text = strings.TrimSpace(text + "\n" + NoImageNote)
		}
		switch m.Role {
		case RoleSystem:
			if t := strings.TrimSpace(text); t != "" {
				system = append(system, t)
			}
		case RoleAssistant:
			for _, tc := range m.ToolCalls {
				text += "\n[used " + tc.Name + "]"
			}
			add("assistant", text)
		case RoleTool:
			add("user", "Result of a tool:\n"+text)
		default:
			add("user", text)
		}
	}
	if len(out) == 0 || out[0].Role != "user" { // templates that need a user turn first get an empty-looking one
		out = append([]PhoneMsg{{Role: "user", Content: "(continue)"}}, out...)
	}
	return append([]PhoneMsg{{Role: "system", Content: strings.Join(system, "\n\n")}}, out...)
}
