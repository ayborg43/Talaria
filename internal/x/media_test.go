package x

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A post with a picture uploads it first and posts with its media id.
func TestAPictureIsUploadedAndPostedWithTheText(t *testing.T) {
	var got map[string]any
	var upload []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/upload":
			f, _, err := r.FormFile("media")
			if err != nil || r.FormValue("media_category") != "tweet_image" {
				w.WriteHeader(400)
				return
			}
			upload, _ = io.ReadAll(f)
			w.Write([]byte(`{"data":{"id":"777"}}`))
		case "/tweets":
			json.NewDecoder(r.Body).Decode(&got)
			w.Write([]byte(`{"data":{"id":"1","text":"hi"}}`))
		}
	}))
	defer srv.Close()
	s := &Service{Client: &Client{Token: "t", BaseURL: srv.URL}}
	if _, err := s.PostWith(context.Background(), "hi", "", "a.png", "image/png", []byte("PNGDATA")); err != nil {
		t.Fatal(err)
	}
	if string(upload) != "PNGDATA" {
		t.Fatalf("upload: %q", upload)
	}
	media, _ := got["media"].(map[string]any)
	if ids, _ := media["media_ids"].([]any); len(ids) != 1 || ids[0] != "777" {
		t.Fatalf("post: %+v", got)
	}
}
