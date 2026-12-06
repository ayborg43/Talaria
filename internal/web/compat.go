package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// An OpenAI-compatible door. Open WebUI, Cursor, a script using an OpenAI library, anything that can talk to
// "an OpenAI-style server" can point at this address and use Talaria as the model: POST /v1/chat/completions
// answers, streaming or not, and GET /v1/models lists the one model there is, "talaria".
//
// Like the AG-UI door it is a second way into the one conversation and not a second agent: what the client sends
// is a message to the web chat, so the agent answers with its own tools, notes, permissions and history, and the
// page shows the exchange as it happens. It is not a way to borrow the model behind it (no model keys are
// reachable here, and the "model" a client asks for is ignored). It opens with the same key as the AG-UI door,
// TALARIA_AGUI_KEY, as a bearer token, and is shut without it.
//
// A chat client sends the whole conversation every time; only its newest user message is used, because the
// conversation is kept here. A question that needs your yes is not asked of the client, which has no way to
// answer it: the reply says so, and the question waits on the page like any other.

const (
	compatMaxBody = 1 << 20
	compatModel   = "talaria"
	compatQuiet   = aguiQuiet
	compatMaxRun  = aguiMaxRun
)

// compatErr answers the way the OpenAI API does, which is what its client libraries know how to read.
func compatErr(w http.ResponseWriter, code int, kind, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, map[string]any{"error": map[string]any{"message": msg, "type": kind, "param": nil, "code": nil}})
}

// compatAllowed says whether a request carries the door's key. Unlike the AG-UI door it does not take the signed-in
// page: no page uses this one, and a cookie would let another site's request ride on it.
func (s *Server) compatAllowed(r *http.Request) bool {
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || s.AGUIKey == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(bearer)), []byte(s.AGUIKey)) == 1 {
		return true
	}
	time.Sleep(300 * time.Millisecond) // guesses are slow, and the key is long
	return false
}

func (s *Server) compatModels(w http.ResponseWriter, r *http.Request) {
	if !s.compatAllowed(r) {
		compatErr(w, http.StatusUnauthorized, "invalid_request_error", "this needs the key from TALARIA_AGUI_KEY, as a bearer token")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": []map[string]any{
		{"id": compatModel, "object": "model", "created": 0, "owned_by": "talaria"},
	}})
}

// compatRun hands the conversation one message and passes on what the agent writes, piece by piece, until its run
// ends. out is given text and says whether the client is still there. It returns why it stopped, "" when the run
// ended as it should.
func (s *Server) compatRun(ctx context.Context, text string, out func(string) bool) string {
	// Listen before speaking, so nothing the run does is missed.
	_, seq, epoch, _ := s.Hub.Snapshot()
	ch, cancel := s.Hub.Subscribe(epoch, seq)
	defer cancel()
	s.accept(text, false)

	var (
		first    = true // the first run event only says how things stood when we began listening
		skipEnds = 0    // ends of runs that were already going, which are not ours
		started  = false
		wrote    = false              // something has been passed on, so the next message starts after a break
		texts    = map[int64]string{} // what each assistant message said when last seen
		begun    = map[int64]bool{}   // an assistant message has put its first words on the stream
		asked    = map[int64]string{} // the state of each question already told of
		quiet    = time.NewTimer(compatQuiet)
		limit    = time.NewTimer(compatMaxRun)
	)
	defer quiet.Stop()
	defer limit.Stop()

	say := func(piece string) bool {
		if piece == "" {
			return true
		}
		wrote = true
		return out(piece)
	}
	for {
		select {
		case <-ctx.Done():
			return "the client left" // the run carries on, and is on the page
		case <-limit.C:
			return ""
		case <-quiet.C:
			if !started { // nothing began: the message was answered without the model
				return ""
			}
		case ev, ok := <-ch:
			if !ok {
				return "the conversation closed"
			}
			switch ev.Type {
			case "reset":
				return "the conversation was replaced while this was going"
			case "run":
				switch {
				case first:
					first = false
					if ev.On {
						skipEnds = 1
					}
				case ev.On:
					started = true
				case skipEnds > 0:
					skipEnds--
				case started:
					return ""
				}
			case "msg":
				m := ev.Msg
				if m == nil {
					continue
				}
				switch m.Role {
				case "assistant":
					prev, seen := texts[m.ID]
					texts[m.ID] = m.Text
					piece := ""
					switch {
					case seen && strings.HasPrefix(m.Text, prev):
						piece = m.Text[len(prev):]
					case m.Text != "":
						// New, or rewritten rather than added to: a stream of pieces cannot take words back, so it
						// is said whole, after a break.
						piece = m.Text
						begun[m.ID] = false
					}
					if piece != "" {
						if !begun[m.ID] && wrote {
							piece = "\n\n" + piece
						}
						begun[m.ID] = true
						if !say(piece) {
							return "the client left"
						}
					}
				case "approval":
					if m.State == "pending" && asked[m.ID] != m.State {
						asked[m.ID] = m.State
						note := "[Talaria is waiting for your yes in its web app before it goes on: " + strings.TrimSpace(m.Text) + "]"
						if wrote {
							note = "\n\n" + note
						}
						if !say(note) {
							return "the client left"
						}
					}
				}
			}
		}
	}
}

func (s *Server) compatChat(w http.ResponseWriter, r *http.Request) {
	if !s.compatAllowed(r) {
		compatErr(w, http.StatusUnauthorized, "invalid_request_error", "this needs the key from TALARIA_AGUI_KEY, as a bearer token")
		return
	}
	var in struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, compatMaxBody)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		compatErr(w, http.StatusBadRequest, "invalid_request_error", "that request could not be read as JSON")
		return
	}
	text := ""
	for i := len(in.Messages) - 1; i >= 0; i-- {
		if in.Messages[i].Role == "user" {
			text = strings.TrimSpace(aguiText(in.Messages[i].Content))
			break
		}
	}
	switch {
	case text == "":
		compatErr(w, http.StatusBadRequest, "invalid_request_error", "the request has no message from the user")
		return
	case len([]rune(text)) > maxMessage:
		compatErr(w, http.StatusRequestEntityTooLarge, "invalid_request_error", fmt.Sprintf("that is longer than %d characters", maxMessage))
		return
	}
	// One at a time: every client shares the one open conversation, and two runs at once would tangle their answers.
	if !s.compatGate.TryLock() {
		compatErr(w, http.StatusTooManyRequests, "rate_limit_error", "Talaria is answering another request: try again when it has finished")
		return
	}
	defer s.compatGate.Unlock()

	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
	created := time.Now().Unix()
	w.Header().Set("Cache-Control", "no-store")

	if !in.Stream {
		var b strings.Builder
		why := s.compatRun(r.Context(), text, func(p string) bool { b.WriteString(p); return true })
		if why != "" && b.Len() == 0 {
			compatErr(w, http.StatusBadGateway, "api_error", "no answer: "+why)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": id, "object": "chat.completion", "created": created, "model": compatModel,
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": b.String()}, "finish_reason": "stop"}},
			// The model behind it counts its own tokens, in the usage screen; none are measured here.
			"usage": map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
		})
		return
	}

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	chunk := func(delta map[string]any, finish any) bool {
		raw, _ := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created, "model": compatModel,
			"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return false
		}
		rc.Flush()
		return true
	}
	if !chunk(map[string]any{"role": "assistant", "content": ""}, nil) {
		return
	}
	why := s.compatRun(r.Context(), text, func(p string) bool { return chunk(map[string]any{"content": p}, nil) })
	if why == "the client left" {
		return
	}
	if why != "" { // say it in the answer: a stream cannot carry an error once it has begun
		chunk(map[string]any{"content": "\n\n[" + why + "]"}, nil)
	}
	if chunk(map[string]any{}, "stop") {
		fmt.Fprint(w, "data: [DONE]\n\n")
		rc.Flush()
	}
}
