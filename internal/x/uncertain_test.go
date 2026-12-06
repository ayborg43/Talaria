package x

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"talaria/internal/tool"
)

// Whether a failed post may have been published decides whether the model may be told to try again.
func TestAPostThatMayHaveGoneThroughIsUncertainAndARefusalIsNot(t *testing.T) {
	for name, c := range map[string]struct {
		handler   http.HandlerFunc
		uncertain bool
	}{
		"X says no (403)": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(403)
			w.Write([]byte(`{"title":"Forbidden"}`))
		}, false},
		"X is down (503)":        {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }, true},
		"the answer never comes": {func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) }, true},
		"published, no id back":  {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"data":{}}`)) }, true},
	} {
		srv := httptest.NewServer(c.handler)
		cl := &Client{Token: "tok", BaseURL: srv.URL, HTTP: srv.Client()}
		_, err := cl.Post(context.Background(), "hello", "")
		srv.Close()
		if err == nil || tool.IsUncertain(err) != c.uncertain {
			t.Errorf("%s: err=%v uncertain=%v, want uncertain=%v", name, err, tool.IsUncertain(err), c.uncertain)
		}
	}
}

// A read has nothing to be unsure of.
func TestAFailedReadIsNeverUncertain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	cl := &Client{Token: "tok", BaseURL: srv.URL, HTTP: srv.Client()}
	_, _, err := cl.Mentions(context.Background(), "1", "", 5)
	if err == nil || tool.IsUncertain(err) {
		t.Fatalf("got %v", err)
	}
}
