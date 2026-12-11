package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"talaria/internal/provider"
)

// What each conversation holds is in a file of its own, read when it is opened and written only when it changed; the
// list in memory holds none of it. A file from before is moved over the first time it is opened.
func TestEachConversationIsKeptInAFileOfItsOwn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "web_chats.json")
	old := map[string]any{"active": "c1", "seq": 2, "convos": []map[string]any{
		{"id": "c1", "title": "Trip", "updated_at": time.Now(), "display": []map[string]any{{"id": 1, "role": "user", "text": "Plan a trip"}},
			"transcript": []map[string]any{{"role": "user", "content": "Plan a trip"}}},
		{"id": "c2", "title": "Taxes", "updated_at": time.Now()},
		{"id": "../evil", "title": "x", "updated_at": time.Now()},
	}}
	raw, _ := json.Marshal(old)
	os.WriteFile(path, raw, 0o600)

	c, err := OpenConvos(path)
	if err != nil {
		t.Fatal(err)
	}
	if idx, _ := os.ReadFile(path); strings.Contains(string(idx), "Plan a trip") {
		t.Fatalf("the list file still holds what a conversation says: %s", idx)
	}
	if _, err := os.Stat(filepath.Join(dir, "web_chats", "c1.json")); err != nil {
		t.Fatal("c1 was not moved to its own file")
	}
	for _, cv := range c.items {
		if cv.Display != nil || cv.Transcript != nil {
			t.Fatal("the list in memory holds a conversation's messages")
		}
	}
	list := c.List()
	if len(list) != 2 || list[0].Messages+list[1].Messages != 1 {
		t.Fatalf("an id that cannot name a file is dropped, and counts are kept: %+v", list)
	}
	got, ok := c.Get("c1")
	if !ok || len(got.Display) != 1 || got.Transcript[0].Content != "Plan a trip" {
		t.Fatalf("%+v", got)
	}

	// An unchanged conversation is not written again.
	body := filepath.Join(dir, "web_chats", "c1.json")
	c.Save("c1", got.Display, got.Transcript)
	before, _ := os.Stat(body)
	time.Sleep(20 * time.Millisecond)
	c.Save("c1", got.Display, got.Transcript)
	if after, _ := os.Stat(body); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("an unchanged conversation was written again")
	}
	c.Save("c1", append(got.Display, &Message{ID: 2, Role: "assistant", Text: "Sure"}), append(got.Transcript, provider.Message{Role: provider.RoleAssistant, Content: "Sure"}))
	if again, _ := OpenConvos(path); again == nil {
		t.Fatal("reopen")
	} else if cv, _ := again.Get("c1"); len(cv.Transcript) != 2 {
		t.Fatalf("a change is kept across a restart: %+v", cv.Transcript)
	}

	// Deleting a conversation removes its file.
	c.Delete("c2")
	c.Save("c2", nil, nil)
	if _, err := c.Delete("c1"); err == nil {
		if _, err := os.Stat(body); !os.IsNotExist(err) {
			t.Fatal("a deleted conversation's file is left behind")
		}
	}
}
