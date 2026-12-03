package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultBase = "https://slack.com/api"

// API is the part of Slack's Web API the gateway uses. Bot is the bot token (xoxb-), which sends and reads; App is the
// app-level token (xapp-), which only opens the Socket Mode connection.
type API struct {
	Base string // default https://slack.com/api; tests point it at a local server
	Bot  string
	App  string
	HTTP *http.Client
}

func NewAPI(bot, app string) *API {
	// No redirects: Go would carry the Authorization header to wherever a redirect points.
	return &API{Base: defaultBase, Bot: bot, App: app,
		HTTP: &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// APIError is Slack saying no. Slack answers 200 with {"ok":false,"error":"..."}, so Code is that error word.
type APIError struct {
	Method     string
	Code       string
	Status     int
	RetryAfter time.Duration // when rate limited
}

func (e *APIError) Error() string {
	switch e.Code {
	case "ratelimited":
		return fmt.Sprintf("slack %s: rate limited, try again in %s", e.Method, e.RetryAfter)
	case "invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive":
		return fmt.Sprintf("slack %s: %s: the token was refused", e.Method, e.Code)
	case "missing_scope":
		return fmt.Sprintf("slack %s: missing_scope: the app lacks a permission it needs (see the README's Slack setup)", e.Method)
	}
	return fmt.Sprintf("slack %s: %s", e.Method, e.Code)
}

// Fatal says retrying cannot help: the token is wrong or gone.
func (e *APIError) Fatal() bool {
	switch e.Code {
	case "invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive", "invalid_app_token":
		return true
	}
	return false
}

const maxResponse = 4 << 20

// do sends one request and decodes Slack's answer into out (which may be nil).
func (a *API) do(ctx context.Context, token, method, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.Base, "/")+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("slack %s: %w", method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return fmt.Errorf("slack %s: %w", method, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return &APIError{Method: method, Code: "ratelimited", Status: resp.StatusCode, RetryAfter: time.Duration(max(secs, 1)) * time.Second}
	}
	var head struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return &APIError{Method: method, Code: "bad_response_" + strconv.Itoa(resp.StatusCode), Status: resp.StatusCode}
	}
	if !head.OK {
		return &APIError{Method: method, Code: head.Error, Status: resp.StatusCode}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (a *API) json(ctx context.Context, method string, in map[string]any, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return a.do(ctx, a.Bot, method, "application/json; charset=utf-8", body, out)
}

func (a *API) form(ctx context.Context, token, method string, in url.Values, out any) error {
	return a.do(ctx, token, method, "application/x-www-form-urlencoded", []byte(in.Encode()), out)
}

// Identity is who the bot is.
type Identity struct {
	UserID string `json:"user_id"`
	User   string `json:"user"`
	Team   string `json:"team"`
}

// AuthTest checks the bot token and says who it belongs to.
func (a *API) AuthTest(ctx context.Context) (Identity, error) {
	var id Identity
	err := a.form(ctx, a.Bot, "auth.test", nil, &id)
	return id, err
}

// OpenSocket asks for a Socket Mode address. Each is good for one connection, within a minute or so.
func (a *API) OpenSocket(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := a.form(ctx, a.App, "apps.connections.open", nil, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", errors.New("slack apps.connections.open: no address came back")
	}
	return out.URL, nil
}

// A Block is one piece of a message's layout; only the two the gateway uses are described.
type Block struct {
	Type     string    `json:"type"`
	Text     *Text     `json:"text,omitempty"`
	Elements []Element `json:"elements,omitempty"`
}

type Text struct {
	Type string `json:"type"` // "mrkdwn" or "plain_text"
	Text string `json:"text"`
}

type Element struct {
	Type     string `json:"type"` // "button"
	Text     *Text  `json:"text"`
	ActionID string `json:"action_id"`
	Value    string `json:"value"`
	Style    string `json:"style,omitempty"` // "primary", "danger" or none
}

// sectionLimit is how much one section block may say.
const sectionLimit = 3000

// Section is a block of text.
func Section(text string) Block {
	r := []rune(text)
	if len(r) > sectionLimit {
		text = string(r[:sectionLimit-1]) + "…"
	}
	return Block{Type: "section", Text: &Text{Type: "mrkdwn", Text: text}}
}

// Actions is a row of buttons (Slack allows five in a row).
func Actions(buttons ...Element) Block { return Block{Type: "actions", Elements: buttons} }

// Button is one button; its value comes back when it is pressed.
func Button(label, value, style string) Element {
	if r := []rune(label); len(r) > 75 {
		label = string(r[:74]) + "…"
	}
	return Element{Type: "button", Text: &Text{Type: "plain_text", Text: label}, ActionID: value, Value: value, Style: style}
}

// PostMessage sends text (with blocks, if any) and returns the message's ts.
func (a *API) PostMessage(ctx context.Context, channel, text string, blocks []Block) (string, error) {
	in := map[string]any{"channel": channel, "text": text, "unfurl_links": false, "unfurl_media": false}
	if len(blocks) > 0 {
		in["blocks"] = blocks
	}
	var out struct {
		TS string `json:"ts"`
	}
	if err := a.json(ctx, "chat.postMessage", in, &out); err != nil {
		return "", err
	}
	return out.TS, nil
}

// UpdateMessage replaces a message the bot sent. With no blocks it also removes any it had, which is how buttons go.
func (a *API) UpdateMessage(ctx context.Context, channel, ts, text string, blocks []Block) error {
	if blocks == nil {
		blocks = []Block{}
	}
	return a.json(ctx, "chat.update", map[string]any{"channel": channel, "ts": ts, "text": text, "blocks": blocks}, nil)
}

// PostEphemeral shows a line to one person in a channel, which nobody else sees and which is not kept.
func (a *API) PostEphemeral(ctx context.Context, channel, user, text string) error {
	return a.json(ctx, "chat.postEphemeral", map[string]any{"channel": channel, "user": user, "text": text}, nil)
}

// OpenIM finds, opening it if need be, the direct-message channel with a person. Asking again gives the same channel.
func (a *API) OpenIM(ctx context.Context, user string) (string, error) {
	var out struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	if err := a.json(ctx, "conversations.open", map[string]any{"users": user}, &out); err != nil {
		return "", err
	}
	return out.Channel.ID, nil
}

// UploadFile sends a file into a channel: Slack's three steps of asking where to put it, putting it there, and saying
// it is finished.
func (a *API) UploadFile(ctx context.Context, channel, name string, data []byte) error {
	var slot struct {
		UploadURL string `json:"upload_url"`
		FileID    string `json:"file_id"`
	}
	if err := a.form(ctx, a.Bot, "files.getUploadURLExternal", url.Values{"filename": {name}, "length": {strconv.Itoa(len(data))}}, &slot); err != nil {
		return err
	}
	if slot.UploadURL == "" || slot.FileID == "" {
		return errors.New("slack files.getUploadURLExternal: no upload address came back")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, slot.UploadURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("slack file upload: %w", err)
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("slack file upload: %s", resp.Status)
	}
	files, _ := json.Marshal([]map[string]string{{"id": slot.FileID, "title": name}})
	return a.form(ctx, a.Bot, "files.completeUploadExternal", url.Values{"files": {string(files)}, "channel_id": {channel}}, nil)
}
