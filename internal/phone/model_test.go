package phone

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"talaria/internal/provider"
)

// streamPhone answers a model request in pieces, each a little apart, then with the whole reply.
type streamPhone struct {
	fakePhone
	pieces []string
	gap    time.Duration
}

func (s *streamPhone) Send(b []byte) error {
	var m struct {
		T    string          `json:"t"`
		ID   uint64          `json:"id"`
		Op   string          `json:"op"`
		Args json.RawMessage `json:"args"`
	}
	json.Unmarshal(b, &m)
	s.mu.Lock()
	s.sent = append(s.sent, string(b))
	s.mu.Unlock()
	if m.T != "req" {
		return nil
	}
	go func() {
		for _, p := range s.pieces {
			time.Sleep(s.gap)
			raw, _ := json.Marshal(map[string]any{"t": "chunk", "id": m.ID, "text": p})
			s.link.Receive(raw)
		}
		raw, _ := json.Marshal(map[string]any{"t": "res", "id": m.ID, "ok": true,
			"data": map[string]any{"text": strings.Join(s.pieces, ""), "model": "tiny", "tokens_in": 12, "tokens_out": len(s.pieces)}})
		s.link.Receive(raw)
	}()
	return nil
}

func TestThePhonesModelStreamsAndOutlastsTheQuietLimit(t *testing.T) {
	h := fast()
	f := &streamPhone{pieces: []string{"Hel", "lo", " there"}, gap: 60 * time.Millisecond}
	f.link = h.Attach(f)
	raw, _ := json.Marshal(map[string]any{"t": "hello", "name": "Test phone", "caps": []string{OpModel}})
	f.link.Receive(raw)

	old := ModelQuiet
	ModelQuiet = 100 * time.Millisecond // shorter than the whole answer, longer than any gap
	defer func() { ModelQuiet = old }()
	var got strings.Builder
	r, err := h.Model(context.Background(), []provider.PhoneMsg{{Role: "user", Content: "hi"}}, 64, func(s string) { got.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "Hello there" || got.String() != "Hello there" || r.TokensIn != 12 {
		t.Fatalf("reply %+v, streamed %q", r, got.String())
	}
}

func TestThePhonesModelNeedsTheSwitch(t *testing.T) {
	h := fast()
	f := &fakePhone{answer: func(string, json.RawMessage) (any, string) { return nil, "" }}
	linked(t, h, f, OpStatus)
	_, err := h.Model(context.Background(), nil, 64, nil)
	if err == nil || !strings.Contains(err.Error(), "On-phone model") {
		t.Fatalf("want the way to turn it on, got %v", err)
	}
}

func TestAQuietPhoneIsGivenUpAndToldToStop(t *testing.T) {
	h := fast()
	f := &streamPhone{} // never answers: no pieces, and its goroutine would answer at once, so use a silent fake instead
	f.link = h.Attach(&f.fakePhone)
	f.fakePhone.link = f.link
	raw, _ := json.Marshal(map[string]any{"t": "hello", "caps": []string{OpModel}})
	f.link.Receive(raw)
	old := ModelQuiet
	ModelQuiet = 50 * time.Millisecond
	defer func() { ModelQuiet = old }()
	_, err := h.Model(context.Background(), nil, 64, nil)
	if err == nil || !strings.Contains(err.Error(), "did not answer in time") {
		t.Fatalf("got %v", err)
	}
	f.fakePhone.mu.Lock()
	defer f.fakePhone.mu.Unlock()
	if last := f.fakePhone.sent[len(f.fakePhone.sent)-1]; !strings.Contains(last, `"t":"cancel"`) {
		t.Fatalf("the phone was not told to stop: %s", last)
	}
}
