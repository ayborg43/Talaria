package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"talaria/internal/config"
	"talaria/internal/speech"
)

// Reading a reply aloud. The page's Read aloud button asks here for the speech of one reply, a piece at a time: the
// first piece is short so sound starts quickly, and the page asks for the next while the last one plays. The speech
// service is any server with an OpenAI-style /audio/speech, chosen in Settings, Voice. With none set up, the page
// uses the browser's own voices instead and never asks here.
//
// Nothing is kept: the text goes to the service for the request, the audio goes back to the page, and neither the
// words nor the sound are stored or logged. The key goes only to the address chosen in Settings.

type speakPreset struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Voice   string `json:"voice"`
	KeyEnv  string `json:"key_env"`
	Note    string `json:"note,omitempty"`
}

var speakPresets = []speakPreset{
	{ID: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1", Model: "tts-1", Voice: "alloy", KeyEnv: "OPENAI_API_KEY",
		Note: "tts-1 is quick and cheap; gpt-4o-mini-tts sounds more natural. Voices include alloy, nova, shimmer, echo, fable and onyx."},
	{ID: "local", Label: "A server of my own", BaseURL: "http://localhost:8880/v1", Model: "kokoro", Voice: "af_bella",
		Note: "Any server with an OpenAI-style /audio/speech, such as Kokoro-FastAPI. One on this machine needs no key, and your replies never leave it."},
}

type speakView struct {
	Available bool          `json:"available"` // a service is set up and can be used now
	BaseURL   string        `json:"base_url"`
	Model     string        `json:"model"`
	Voice     string        `json:"voice"`
	HasKey    bool          `json:"has_key"`
	KeySource string        `json:"key_source,omitempty"` // settings or environment
	KeyEnv    string        `json:"api_key_env,omitempty"`
	Presets   []speakPreset `json:"presets"`
}

func (s *Server) speakView() speakView {
	v := speakView{Presets: speakPresets}
	if s.Cfg == nil {
		return v
	}
	t := s.Cfg.Synthesis
	base, model, voice, key := t.Resolved(s.GetenvOrEmpty)
	_, ok := t.Speaker(s.GetenvOrEmpty)
	v.Available = ok
	v.BaseURL, v.Model, v.Voice, v.KeyEnv = base, model, voice, t.APIKeyEnv
	if !t.Configured() { // nothing chosen yet: show blanks, not the usual service as if it were set up
		v.BaseURL, v.Model, v.Voice = "", "", ""
	}
	if key != "" {
		v.HasKey = true
		v.KeySource = "environment"
		if strings.TrimSpace(t.APIKey) != "" {
			v.KeySource = "settings"
		}
	}
	return v
}

func (s *Server) speakGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.speakView())
}

// speakPost saves which service reads replies aloud. A key left blank keeps the one already saved, and is never sent back.
func (s *Server) speakPost(w http.ResponseWriter, r *http.Request) {
	if s.Cfg == nil {
		fail(w, http.StatusNotImplemented, "settings are not available here")
		return
	}
	var in struct {
		BaseURL    string `json:"base_url"`
		Model      string `json:"model"`
		Voice      string `json:"voice"`
		APIKey     string `json:"api_key"`
		ClearKey   bool   `json:"clear_key"`
		KeyEnv     string `json:"api_key_env"`
		Disconnect bool   `json:"disconnect"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	t := s.Cfg.Synthesis
	if in.Disconnect {
		t = config.Synthesis{}
	} else {
		one := func(v string, n int) string {
			v = strings.Join(strings.Fields(v), " ")
			if r := []rune(v); len(r) > n {
				v = string(r[:n])
			}
			return v
		}
		in.BaseURL = strings.TrimSpace(in.BaseURL)
		if in.KeyEnv != "" && !envName.MatchString(strings.TrimSpace(in.KeyEnv)) {
			fail(w, http.StatusBadRequest, "the key variable is a name such as OPENAI_API_KEY")
			return
		}
		if in.BaseURL != "" {
			u, err := url.Parse(in.BaseURL)
			if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
				fail(w, http.StatusBadRequest, "the address starts with https:// (or http:// for a server on this machine)")
				return
			}
			// The text of your replies and the key go to this address: not in the clear across the internet.
			if u.Scheme == "http" && !(u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") {
				fail(w, http.StatusBadRequest, "an address that is not on this machine must start with https://, because your replies and the key would cross the internet in the clear")
				return
			}
		}
		t.BaseURL, t.Model, t.Voice = in.BaseURL, one(in.Model, 80), one(in.Voice, 80)
		t.APIKeyEnv = strings.TrimSpace(in.KeyEnv)
		switch {
		case in.ClearKey:
			t.APIKey = ""
		case strings.TrimSpace(in.APIKey) != "":
			t.APIKey = strings.TrimSpace(in.APIKey)
		}
	}
	was := s.Cfg.Synthesis
	s.Cfg.Synthesis = t
	if err := s.saveConfigQuiet(); err != nil {
		s.Cfg.Synthesis = was
		fail(w, http.StatusInternalServerError, "could not save settings")
		return
	}
	writeJSON(w, http.StatusOK, s.speakView())
}

func (s *Server) speaker() (*speech.Speaker, bool) {
	if s.Cfg == nil {
		return nil, false
	}
	return s.Cfg.Synthesis.Speaker(s.GetenvOrEmpty)
}

// speakLimiter lets two pieces be made at once (the next while one plays) and a few dozen a minute, so a stuck page
// cannot run up a bill.
type speakLimiter struct {
	busy  int
	times []time.Time
}

const (
	speakAtOnce    = 2
	speakPerMinute = 60
	speakMaxBody   = 64 << 10
)

func (s *Server) speakAcquire() (release func(), reason string) {
	s.speakMu.Lock()
	defer s.speakMu.Unlock()
	now := time.Now()
	recent := s.speakLim.times[:0]
	for _, t := range s.speakLim.times {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	s.speakLim.times = recent
	switch {
	case s.speakLim.busy >= speakAtOnce:
		return nil, "it is already reading: wait for that to finish"
	case len(recent) >= speakPerMinute:
		return nil, "that is a lot of speech in a minute: wait a little"
	}
	s.speakLim.busy++
	s.speakLim.times = append(s.speakLim.times, now)
	return func() { s.speakMu.Lock(); s.speakLim.busy--; s.speakMu.Unlock() }, ""
}

// speakTest has the service say a few words, to prove the address, model, voice and key work.
func (s *Server) speakTest(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.speaker()
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": "No speech service is set up yet, or it needs a key that is not there."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	audio, _, err := sp.Speak(ctx, "Talaria can read aloud.")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "detail": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": "The speech service answered with " + strconv.Itoa(len(audio)/1024+1) + " KB of audio."})
}

// speakSay returns the speech for one piece of a reply. The body is the reply's text and the number of the piece; the
// pieces are the same every time for the same text (see speech.Parts), and X-Parts says how many there are.
func (s *Server) speakSay(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.speaker()
	if !ok {
		fail(w, http.StatusNotImplemented, "no speech service is set up: add one in Settings, Voice")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, speakMaxBody)
	var in struct {
		Text string `json:"text"`
		Part int    `json:"part"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	parts := speech.Parts(in.Text)
	switch {
	case len(parts) == 0:
		fail(w, http.StatusBadRequest, speech.ErrNothingToSay.Error())
		return
	case in.Part < 0 || in.Part >= len(parts):
		fail(w, http.StatusBadRequest, "there is no such piece of that reply")
		return
	}
	release, why := s.speakAcquire()
	if release == nil {
		fail(w, http.StatusTooManyRequests, why)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	audio, kind, err := sp.Speak(ctx, parts[in.Part])
	switch {
	case errors.Is(err, speech.ErrSpeakBusy):
		fail(w, http.StatusTooManyRequests, err.Error())
		return
	case err != nil:
		if ctx.Err() != nil && r.Context().Err() != nil {
			return // the page went away
		}
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.logf("web: part %d of %d of a reply was read aloud (%d characters)", in.Part+1, len(parts), len([]rune(parts[in.Part]))) // sizes only: never the words
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("X-Parts", strconv.Itoa(len(parts)))
	h.Set("Content-Length", strconv.Itoa(len(audio)))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	w.Write(audio)
}
