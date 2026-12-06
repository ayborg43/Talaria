package speech

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPlainTakesTheMarkupOutOfAReply(t *testing.T) {
	md := "# Plan\n\nHere is **the** `plan`, see [the docs](https://example.com/x) or https://example.com/raw.\n\n- first item\n- second item.\n\n```go\nfmt.Println(1)\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n> quoted line\n![chart](https://x/y.png)"
	got := Plain(md)
	for _, bad := range []string{"#", "**", "`", "](", "https://", "fmt.Println", "|---", "|"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q is still in %q", bad, got)
		}
	}
	for _, want := range []string{"Plan.", "the plan", "the docs", "a link", "first item.", "second item.", "There is some code here", "a, b.", "1, 2.", "quoted line", "chart"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from %q", want, got)
		}
	}
}

func TestPartsAreSentencesWithAShortFirstOne(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		b.WriteString("This is sentence number one more than before and it has some words in it. ")
	}
	parts := Parts(b.String())
	if len(parts) < 4 {
		t.Fatalf("only %d parts", len(parts))
	}
	if n := utf8.RuneCountInString(parts[0]); n > FirstChunk {
		t.Errorf("the first part is %d characters", n)
	}
	for i, p := range parts {
		if n := utf8.RuneCountInString(p); n > LaterChunk {
			t.Errorf("part %d is %d characters", i, n)
		}
		if !strings.HasSuffix(p, ".") {
			t.Errorf("part %d does not end at a sentence: %q", i, p)
		}
	}
	// The same text gives the same pieces, which is what lets a page ask for them by number.
	again := Parts(b.String())
	if strings.Join(again, "|") != strings.Join(parts, "|") {
		t.Error("the pieces changed between two calls")
	}
	// Nothing is lost.
	if strings.Join(strings.Fields(strings.Join(parts, " ")), " ") != strings.Join(strings.Fields(Plain(b.String())), " ") {
		t.Error("words were lost in the cutting")
	}
}

func TestOneVeryLongSentenceIsStillCut(t *testing.T) {
	long := strings.Repeat("word ", 400) // 2000 characters, no full stop
	parts := Parts(long)
	if len(parts) < 4 {
		t.Fatalf("%d parts", len(parts))
	}
	for i, p := range parts {
		if utf8.RuneCountInString(p) > LaterChunk {
			t.Errorf("part %d is %d characters", i, utf8.RuneCountInString(p))
		}
	}
}

func TestAReplyIsCutAtASentenceWhenItIsTooLong(t *testing.T) {
	text := strings.Repeat("A short sentence here. ", 600) // well over the cap
	var n int
	for _, p := range Parts(text) {
		n += utf8.RuneCountInString(p)
	}
	if n > MaxSpeakTotal || n < MaxSpeakTotal/2 {
		t.Fatalf("%d characters would be read", n)
	}
}

func TestNothingToSayIsNotSent(t *testing.T) {
	if got := Parts("```\ncode only\n```"); len(got) != 1 || !strings.Contains(got[0], "some code here") || strings.Contains(got[0], "code only") {
		t.Fatalf("code is announced, not read: %q", got)
	}
	if len(Parts("   \n\n  ")) != 0 {
		t.Fatal("blank text made parts")
	}
	if _, _, err := (&Speaker{}).Speak(context.Background(), "  "); !errors.Is(err, ErrNothingToSay) {
		t.Fatalf("%v", err)
	}
}

func TestSpeakAsksAnOpenAIStyleServerAndReturnsTheAudio(t *testing.T) {
	var got map[string]any
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("ID3fake"))
	}))
	defer srv.Close()
	sp := &Speaker{BaseURL: srv.URL + "/v1/", Model: "tts-1", Voice: "alloy", Key: "k"}
	audio, kind, err := sp.Speak(context.Background(), "Hello there.")
	if err != nil || string(audio) != "ID3fake" || kind != "audio/mpeg" {
		t.Fatalf("%q %q %v", audio, kind, err)
	}
	if path != "/v1/audio/speech" || auth != "Bearer k" || got["input"] != "Hello there." || got["voice"] != "alloy" || got["model"] != "tts-1" || got["response_format"] != "mp3" {
		t.Fatalf("path=%s auth=%s body=%v", path, auth, got)
	}
}

func TestSpeakSaysWhyAServiceRefused(t *testing.T) {
	for code, want := range map[int]error{401: ErrSpeakRefused, 429: ErrSpeakBusy} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		_, _, err := (&Speaker{BaseURL: srv.URL, Model: "m", Voice: "v"}).Speak(context.Background(), "hi")
		srv.Close()
		if !errors.Is(err, want) {
			t.Errorf("%d gave %v", code, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"voice not found"}}`)
	}))
	defer srv.Close()
	_, _, err := (&Speaker{BaseURL: srv.URL, Model: "m", Voice: "v", Key: "SECRETKEY"}).Speak(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "voice not found") || strings.Contains(err.Error(), "SECRETKEY") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("%v", err)
	}
}
