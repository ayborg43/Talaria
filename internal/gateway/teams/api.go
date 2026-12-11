package teams

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// trustedHosts are where Microsoft's conversation services live. The app's token is sent to a conversation's service
// address, so an address that is not one of these is never called, whatever an activity says.
var trustedHosts = []string{".botframework.com", ".trafficmanager.net", ".teams.microsoft.com", ".botframework.azure.us", ".teams.microsoft.us"}

// TrustedService says whether a service address is one of Microsoft's.
func TrustedService(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, s := range trustedHosts {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}

// API sends to Teams conversations through the Bot Framework's connector.
type API struct {
	Tokens *Tokens
	HTTP   *http.Client
	// Trust says whether a service address may be called; default TrustedService. Tests trust their own server.
	Trust func(string) bool
}

// errGone is an update of an activity that is no longer there.
var errGone = errors.New("the message is gone")

func (a *API) trusted(service string) bool {
	if a.Trust != nil {
		return a.Trust(service)
	}
	return TrustedService(service)
}

// Card is an Adaptive Card: text, and buttons that send data back.
type Card struct {
	Text    string
	Buttons []Button
}

type Button struct{ Title, Data string }

// activity is what is sent: a message (text, perhaps a card) or typing.
func activity(kind, text string, card *Card) map[string]any {
	m := map[string]any{"type": kind}
	if text != "" {
		m["text"], m["textFormat"] = text, "markdown"
	}
	if card != nil {
		var actions []map[string]any
		for _, b := range card.Buttons {
			actions = append(actions, map[string]any{"type": "Action.Submit", "title": b.Title, "data": map[string]string{"talaria": b.Data}})
		}
		m["attachments"] = []map[string]any{{"contentType": "application/vnd.microsoft.card.adaptive", "content": map[string]any{
			"type": "AdaptiveCard", "version": "1.4", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
			"body":    []map[string]any{{"type": "TextBlock", "text": card.Text, "wrap": true}},
			"actions": actions,
		}}}
	}
	return m
}

func (a *API) call(ctx context.Context, method, service, path string, body any) (string, error) {
	if !a.trusted(service) {
		return "", fmt.Errorf("%q is not a Microsoft service address, so nothing was sent to it", service)
	}
	tok, err := a.Tokens.Token(ctx)
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(service, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	c := a.HTTP
	if c == nil {
		// No redirects: the token must not be carried to wherever a redirect points.
		c = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("Teams is not answering: %w", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound && method == http.MethodPut {
		return "", errGone
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("Teams says no: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(out[:min(len(out), 200)])))
	}
	var r struct {
		ID string `json:"id"`
	}
	json.Unmarshal(out, &r)
	return r.ID, nil
}

func convPath(conv string) string { return "/v3/conversations/" + url.PathEscape(conv) + "/activities" }

// Send posts a message, with a card when given, and returns its activity id.
func (a *API) Send(ctx context.Context, service, conv, text string, card *Card) (string, error) {
	return a.call(ctx, http.MethodPost, service, convPath(conv), activity("message", text, card))
}

// Update replaces a message the bot sent with text alone (any buttons go).
func (a *API) Update(ctx context.Context, service, conv, id, text string) error {
	_, err := a.call(ctx, http.MethodPut, service, convPath(conv)+"/"+url.PathEscape(id), activity("message", text, nil))
	return err
}

// Typing shows that the bot is working.
func (a *API) Typing(ctx context.Context, service, conv string) error {
	_, err := a.call(ctx, http.MethodPost, service, convPath(conv), activity("typing", "", nil))
	return err
}
