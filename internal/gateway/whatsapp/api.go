// Package whatsapp is a WhatsApp gateway on Meta's Cloud API: a webhook Meta calls with each message and button press,
// the Graph API for sending, an allowlist of phone numbers, and button approvals for risky tools.
//
// WhatsApp differs from the other chat services in three ways the gateway works around. A message cannot be edited, so
// replies are sent once, finished, instead of streamed. A message carries at most three buttons. And Meta lets a business
// write freely only within 24 hours of the person's last message, so a scheduled result for someone who has been quiet
// longer fails with a plain explanation instead of being lost silently.
package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const defaultBase = "https://graph.facebook.com/v21.0"

// API is the part of the Graph API the gateway uses. Token is a permanent access token for the business account (a
// system user's), PhoneID the number's ID (not the number itself).
type API struct {
	Base    string // default https://graph.facebook.com/v21.0; tests point it at a local server
	Token   string
	PhoneID string
	HTTP    *http.Client
}

func NewAPI(token, phoneID string) *API {
	// No redirects: Go would carry the Authorization header to wherever a redirect points.
	return &API{Base: defaultBase, Token: token, PhoneID: phoneID,
		HTTP: &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// APIError is Meta saying no.
type APIError struct {
	Status  int
	Code    int
	Message string
}

// reengagement is Meta's code for writing outside the 24 hours that follow the person's last message.
const reengagement = 131047

func (e *APIError) Error() string {
	msg := "whatsapp: " + e.Message
	switch {
	case e.Code == reengagement:
		msg += " (WhatsApp lets Talaria write only within 24 hours of your last message: send it anything, and what was waiting arrives with the next one)"
	case e.Code == 190 || e.Status == http.StatusUnauthorized:
		msg += " (the access token was refused: it may have expired or been revoked)"
	}
	if e.Code != 0 {
		msg += fmt.Sprintf(" [code %d]", e.Code)
	}
	return msg
}

// Fatal says retrying cannot help: the token is wrong or gone.
func (e *APIError) Fatal() bool { return e.Code == 190 || e.Status == http.StatusUnauthorized }

const maxResponse = 1 << 20

func (a *API) do(ctx context.Context, method, path, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.Base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("whatsapp: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return fmt.Errorf("whatsapp: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Message   string `json:"message"`
				Code      int    `json:"code"`
				ErrorData struct {
					Details string `json:"details"`
				} `json:"error_data"`
			} `json:"error"`
		}
		json.Unmarshal(raw, &e)
		msg := e.Error.Message
		if d := e.Error.ErrorData.Details; d != "" && d != msg {
			msg += ": " + d
		}
		if msg == "" {
			msg = resp.Status
		}
		return &APIError{Status: resp.StatusCode, Code: e.Error.Code, Message: msg}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (a *API) postJSON(ctx context.Context, path string, in any, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return a.do(ctx, http.MethodPost, path, "application/json", bytes.NewReader(body), out)
}

// Me checks the token and the number, and says whose it is.
func (a *API) Me(ctx context.Context) (name, number string, err error) {
	var out struct {
		Name   string `json:"verified_name"`
		Number string `json:"display_phone_number"`
	}
	err = a.do(ctx, http.MethodGet, "/"+a.PhoneID+"?fields=verified_name,display_phone_number", "", nil, &out)
	return out.Name, out.Number, err
}

func (a *API) send(ctx context.Context, to string, fields map[string]any) (string, error) {
	msg := map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": to}
	for k, v := range fields {
		msg[k] = v
	}
	var out struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := a.postJSON(ctx, "/"+a.PhoneID+"/messages", msg, &out); err != nil {
		return "", err
	}
	if len(out.Messages) == 0 {
		return "", errors.New("whatsapp: no message id came back")
	}
	return out.Messages[0].ID, nil
}

// SendText sends a plain message.
func (a *API) SendText(ctx context.Context, to, text string) (string, error) {
	return a.send(ctx, to, map[string]any{"type": "text", "text": map[string]any{"body": text, "preview_url": false}})
}

// bodyLimit is the most an interactive message's text may hold.
const bodyLimit = 1024

// Button is a reply button: at most three to a message, with titles of at most 20 characters.
type Button struct{ ID, Title string }

// SendButtons sends text with up to three reply buttons.
func (a *API) SendButtons(ctx context.Context, to, body string, buttons []Button) (string, error) {
	var bs []map[string]any
	for _, b := range buttons {
		bs = append(bs, map[string]any{"type": "reply", "reply": map[string]any{"id": b.ID, "title": clip(b.Title, 20)}})
	}
	return a.send(ctx, to, map[string]any{"type": "interactive", "interactive": map[string]any{
		"type": "button", "body": map[string]any{"text": clip(body, bodyLimit)}, "action": map[string]any{"buttons": bs}}})
}

// SendList sends text with a menu of up to ten rows, for more choices than buttons allow.
func (a *API) SendList(ctx context.Context, to, body string, rows []Button) (string, error) {
	var rs []map[string]any
	for _, r := range rows {
		rs = append(rs, map[string]any{"id": r.ID, "title": clip(r.Title, 24)})
	}
	return a.send(ctx, to, map[string]any{"type": "interactive", "interactive": map[string]any{
		"type": "list", "body": map[string]any{"text": clip(body, bodyLimit)},
		"action": map[string]any{"button": "Choose", "sections": []any{map[string]any{"title": "Options", "rows": rs}}}}})
}

// maxDocument is the largest file the gateway will send.
const maxDocument = 25 << 20

// SendDocument sends a file: Meta takes the bytes first and gives back an id to attach to the message.
func (a *API) SendDocument(ctx context.Context, to, name string, data []byte) error {
	if len(data) > maxDocument {
		return fmt.Errorf("whatsapp: %s is %d MB, more than the %d MB Talaria sends here", name, len(data)>>20, maxDocument>>20)
	}
	kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if kind == "" {
		kind = "application/octet-stream"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("messaging_product", "whatsapp")
	mw.WriteField("type", kind)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filepath.Base(name)))
	h.Set("Content-Type", kind)
	part, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	part.Write(data)
	mw.Close()
	var up struct {
		ID string `json:"id"`
	}
	if err := a.do(ctx, http.MethodPost, "/"+a.PhoneID+"/media", mw.FormDataContentType(), &buf, &up); err != nil {
		return err
	}
	if up.ID == "" {
		return errors.New("whatsapp: the upload gave no media id")
	}
	_, err = a.send(ctx, to, map[string]any{"type": "document", "document": map[string]any{"id": up.ID, "filename": filepath.Base(name)}})
	return err
}

// clip shortens s to n characters, ending in an ellipsis when it was cut.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// number is a phone number as the Graph API writes it: digits only, country code first.
func number(id int64) string { return strconv.FormatInt(id, 10) }
