package slack

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"talaria/internal/gateway/discord" // its WebSocket client is a general one: the same few frame types are all Slack uses
)

// Socket Mode: Slack opens a WebSocket to us instead of calling a public address. Each event and button press arrives in
// an envelope that must be acknowledged within three seconds, by sending back its envelope_id.

// Socket keeps a Socket Mode connection open until its context ends, and hands each acknowledged envelope to Handle.
type Socket struct {
	API  *API
	Logf func(format string, args ...any)
	// Handle is called, in order, with the kind of an envelope ("events_api" or "interactive") and its payload. It
	// must not block for long: the connection is not read while it runs.
	Handle func(kind string, payload json.RawMessage)
	// Backoff is the wait before reconnecting after a failure; tests replace it.
	Backoff func(attempt int) time.Duration
	// IdleLimit is how long the connection may say nothing before it is taken for dead (Slack pings about every 30s).
	IdleLimit time.Duration
}

func (s *Socket) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

func (s *Socket) backoff(attempt int) time.Duration {
	if s.Backoff != nil {
		return s.Backoff(attempt)
	}
	return min(time.Duration(1<<min(attempt, 5))*time.Second, 30*time.Second)
}

type envelope struct {
	Type       string          `json:"type"`
	EnvelopeID string          `json:"envelope_id"`
	Payload    json.RawMessage `json:"payload"`
	Reason     string          `json:"reason"`
}

// Run stays connected until ctx ends. It returns an error only when reconnecting cannot help, such as a token Slack refuses.
func (s *Socket) Run(ctx context.Context) error {
	failures := 0
	for ctx.Err() == nil {
		addr, err := s.API.OpenSocket(ctx)
		if err == nil {
			var up bool
			if up, err = s.session(ctx, addr); up {
				failures = 0 // it worked for a while: the next failure starts the waits over
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ae *APIError
		if errors.As(err, &ae) && ae.Fatal() {
			return err
		}
		if err != nil {
			failures++
			s.logf("slack: connection lost: %v", err)
		}
		wait := s.backoff(failures)
		if err == nil {
			wait = 0 // Slack asked us to reconnect, which it does every few hours: no need to wait
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

// session runs one connection until it ends. up says it got as far as Slack's hello.
func (s *Socket) session(ctx context.Context, addr string) (up bool, err error) {
	conn, err := discord.Dial(ctx, addr, nil)
	if err != nil {
		return false, err
	}
	defer conn.Close(1000, "")
	stop := context.AfterFunc(ctx, func() { conn.Close(1000, "shutting down") })
	defer stop()

	idle := s.IdleLimit
	if idle <= 0 {
		idle = 2 * time.Minute
	}
	for {
		conn.SetReadDeadline(time.Now().Add(idle))
		raw, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return up, nil
			}
			return up, err
		}
		var env envelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		switch env.Type {
		case "hello":
			up = true
		case "disconnect":
			return up, nil // Slack is moving us to a fresh connection (it says so a few seconds before it closes this one)
		case "events_api", "interactive", "slash_commands":
			if env.EnvelopeID != "" {
				ack, _ := json.Marshal(map[string]string{"envelope_id": env.EnvelopeID})
				if err := conn.WriteText(ack); err != nil {
					return up, err
				}
			}
			if env.Type != "slash_commands" && s.Handle != nil {
				s.Handle(env.Type, env.Payload)
			}
		}
	}
}
