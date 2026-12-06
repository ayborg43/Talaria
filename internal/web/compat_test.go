package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func compatPost(t *testing.T, r *rig, body any, key string) (*http.Response, []byte) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", r.ts.URL+"/v1/chat/completions", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req) // no cookie jar: this is not the page
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func TestTheOpenAIDoorIsShutWithoutItsKey(t *testing.T) {
	r := newRig(t)
	body := map[string]any{"messages": []map[string]any{{"role": "user", "content": "hello"}}}
	if resp, _ := compatPost(t, r, body, ""); resp.StatusCode != 401 {
		t.Fatalf("no key set, no token: %d", resp.StatusCode)
	}
	if resp, _ := compatPost(t, r, body, "anything"); resp.StatusCode != 401 {
		t.Fatalf("no key set, a made-up token: %d", resp.StatusCode)
	}
	r.srv.AGUIKey = aguiTestKey
	if resp, _ := compatPost(t, r, body, aguiTestKey+"x"); resp.StatusCode != 401 {
		t.Fatalf("a wrong key: %d", resp.StatusCode)
	}
	resp, raw := compatPost(t, r, body, "")
	var shape struct {
		Error struct{ Message, Type string }
	}
	if json.Unmarshal(raw, &shape); resp.StatusCode != 401 || shape.Error.Message == "" || shape.Error.Type == "" {
		t.Fatalf("an error is not in the OpenAI shape: %d %s", resp.StatusCode, raw)
	}
	if msgs, _, _, _ := r.hub.Snapshot(); len(msgs) != 0 {
		t.Fatalf("a refused request left %d messages in the conversation", len(msgs))
	}
	// The signed-in page's cookie does not open it either.
	req, _ := http.NewRequest("GET", r.ts.URL+"/v1/models", nil)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 401 {
		t.Fatalf("models without the key: %v %v", resp, err)
	}
}

func TestAnOpenAIRequestGetsTheAnswerAndTheConversationHasIt(t *testing.T) {
	r := newRig(t)
	r.srv.AGUIKey = aguiTestKey
	resp, raw := compatPost(t, r, map[string]any{"model": "gpt-4o", "messages": []map[string]any{
		{"role": "system", "content": "be brief"},
		{"role": "user", "content": "an earlier question"},
		{"role": "assistant", "content": "an earlier answer"},
		{"role": "user", "content": []map[string]string{{"type": "text", "text": "hello "}, {"type": "text", "text": "there"}}},
	}}, aguiTestKey)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	var out struct {
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Message      struct{ Role, Content string }
			FinishReason string `json:"finish_reason"`
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Object != "chat.completion" || out.Model != "talaria" || len(out.Choices) != 1 ||
		out.Choices[0].Message.Role != "assistant" || out.Choices[0].Message.Content != "echo: hello there" || out.Choices[0].FinishReason != "stop" {
		t.Fatalf("answer: %s", raw)
	}
	// Only the newest thing the user said was used, and it is the page's conversation too.
	msgs, _, _, _ := r.hub.Snapshot()
	if len(msgs) != 2 || msgs[0].Text != "hello there" || msgs[1].Text != "echo: hello there" {
		t.Fatalf("the page shows %+v", msgs)
	}
}

func TestAnOpenAIStreamIsChunksThenDone(t *testing.T) {
	r := newRig(t)
	r.srv.AGUIKey = aguiTestKey
	resp, raw := compatPost(t, r, map[string]any{"stream": true, "messages": []map[string]any{{"role": "user", "content": "hi"}}}, aguiTestKey)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var text string
	var sawRole, sawStop, done bool
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		if done {
			t.Fatalf("something came after [DONE]: %q", line)
		}
		if line == "[DONE]" {
			done = true
			continue
		}
		var c struct {
			Object  string `json:"object"`
			Choices []struct {
				Delta        struct{ Role, Content string }
				FinishReason *string `json:"finish_reason"`
			}
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil || c.Object != "chat.completion.chunk" || len(c.Choices) != 1 {
			t.Fatalf("a chunk is not one: %q", line)
		}
		sawRole = sawRole || c.Choices[0].Delta.Role == "assistant"
		text += c.Choices[0].Delta.Content
		if c.Choices[0].FinishReason != nil && *c.Choices[0].FinishReason == "stop" {
			sawStop = true
		}
	}
	if !sawRole || !sawStop || !done || text != "echo: hi" {
		t.Fatalf("role=%v stop=%v done=%v text=%q\n%s", sawRole, sawStop, done, text, raw)
	}
}

func TestAnOpenAIRequestWithNothingFromTheUserIsRefused(t *testing.T) {
	r := newRig(t)
	r.srv.AGUIKey = aguiTestKey
	for _, body := range []any{map[string]any{}, map[string]any{"messages": []map[string]any{{"role": "assistant", "content": "hi"}}}, map[string]any{"messages": []map[string]any{{"role": "user", "content": "  "}}}} {
		if resp, _ := compatPost(t, r, body, aguiTestKey); resp.StatusCode != 400 {
			t.Errorf("%v answered %d", body, resp.StatusCode)
		}
	}
}

func TestAnOpenAIRequestTellsOfAQuestionItCannotAsk(t *testing.T) {
	r := newRig(t)
	r.srv.AGUIKey = aguiTestKey
	done := make(chan string, 1)
	go func() {
		_, raw := compatPost(t, r, map[string]any{"messages": []map[string]any{{"role": "user", "content": "run it"}}}, aguiTestKey)
		done <- string(raw)
	}()
	var token string
	for deadline := time.Now().Add(10 * time.Second); token == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if p := r.hub.Pending(); len(p) == 1 {
			token = p[0].Token
		}
	}
	if token == "" {
		t.Fatal("no question was raised")
	}
	// While it waits, a second request is turned away rather than tangled into the same conversation.
	if resp, _ := compatPost(t, r, map[string]any{"messages": []map[string]any{{"role": "user", "content": "and this"}}}, aguiTestKey); resp.StatusCode != 429 {
		t.Fatalf("a second request while one runs: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("POST", r.ts.URL+"/api/agui/approve", strings.NewReader(`{"token":"`+token+`","choice":"allow"}`))
	req.Header.Set("Authorization", "Bearer "+aguiTestKey)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 204 {
		t.Fatalf("answering: %v %v", resp, err)
	}
	select {
	case got := <-done:
		if !strings.Contains(got, "waiting for your yes") {
			t.Fatalf("the answer does not say a question was waiting: %s", got)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the request never ended")
	}
}

func TestTheOpenAIModelList(t *testing.T) {
	r := newRig(t)
	r.srv.AGUIKey = aguiTestKey
	req, _ := http.NewRequest("GET", r.ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+aguiTestKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v %v", resp, err)
	}
	defer resp.Body.Close()
	var out struct {
		Object string
		Data   []struct{ ID string }
	}
	if json.NewDecoder(resp.Body).Decode(&out); out.Object != "list" || len(out.Data) != 1 || out.Data[0].ID != "talaria" {
		t.Fatalf("%+v", out)
	}
}
