package whatsapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Message is one thing a person sent, reduced to what the gateway acts on.
type Message struct {
	From string // the sender's number: digits, country code first
	ID   string
	Kind string // "text", "interactive", or what else it was ("image", "audio", ...)
	Text string // the words, for text
	// Reply is the id of the button or list row the person chose, for an interactive reply.
	Reply string
}

// Webhook is the address Meta calls. Meta first checks it with a GET that carries the verify token chosen when the
// webhook was set up, and from then on POSTs each event signed with the app secret; one that is not signed correctly is
// refused, so nobody who finds the address can pose as Meta.
type Webhook struct {
	VerifyToken string
	AppSecret   string
	// PhoneID, if set, drops events for any other number the app serves.
	PhoneID string
	// Handle is called, in order, with each person's message. It must not block for long.
	Handle func(Message)
	Logf   func(format string, args ...any)
}

// maxBody bounds an event: they are small, and the address is on the internet.
const maxBody = 1 << 20

func (w *Webhook) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}

func (w *Webhook) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		if q.Get("hub.mode") != "subscribe" || w.VerifyToken == "" ||
			subtle.ConstantTimeCompare([]byte(q.Get("hub.verify_token")), []byte(w.VerifyToken)) != 1 {
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		rw.Header().Set("Content-Type", "text/plain")
		io.WriteString(rw, q.Get("hub.challenge"))
	case http.MethodPost:
		body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxBody))
		if err != nil {
			http.Error(rw, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		if !w.signed(r.Header.Get("X-Hub-Signature-256"), body) {
			w.logf("whatsapp: refused a call that was not signed by Meta")
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		rw.WriteHeader(http.StatusOK) // answer first: Meta retries a call that is slow to be answered
		if f, ok := rw.(http.Flusher); ok {
			f.Flush()
		}
		for _, m := range w.parse(body) {
			if w.Handle != nil {
				w.Handle(m)
			}
		}
	default:
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// signed checks X-Hub-Signature-256: "sha256=" and the hex HMAC-SHA256 of the body under the app secret.
func (w *Webhook) signed(header string, body []byte) bool {
	if w.AppSecret == "" {
		return false // with no secret nothing can be checked, so nothing is believed
	}
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(w.AppSecret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

type event struct {
	Entry []struct {
		Changes []struct {
			Value struct {
				Metadata struct {
					PhoneID string `json:"phone_number_id"`
				} `json:"metadata"`
				Messages []struct {
					From string `json:"from"`
					ID   string `json:"id"`
					Type string `json:"type"`
					Text struct {
						Body string `json:"body"`
					} `json:"text"`
					Interactive struct {
						ButtonReply struct {
							ID string `json:"id"`
						} `json:"button_reply"`
						ListReply struct {
							ID string `json:"id"`
						} `json:"list_reply"`
					} `json:"interactive"`
				} `json:"messages"`
			} `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

func (w *Webhook) parse(body []byte) []Message {
	var ev event
	if json.Unmarshal(body, &ev) != nil {
		return nil
	}
	var out []Message
	for _, e := range ev.Entry {
		for _, c := range e.Changes {
			if w.PhoneID != "" && c.Value.Metadata.PhoneID != w.PhoneID {
				continue
			}
			for _, m := range c.Value.Messages {
				msg := Message{From: m.From, ID: m.ID, Kind: m.Type, Text: m.Text.Body}
				if m.Type == "interactive" {
					msg.Reply = m.Interactive.ButtonReply.ID
					if msg.Reply == "" {
						msg.Reply = m.Interactive.ListReply.ID
					}
				}
				out = append(out, msg)
			}
		}
	}
	return out
}
