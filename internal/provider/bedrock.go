package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Bedrock talks to Amazon Bedrock through its Converse API, which takes the same request for every model it hosts
// (Claude, Llama, Mistral, Nova and the rest). Two ways to sign in, the first winning when both are given:
//
//   - a Bedrock API key (AWS_BEARER_TOKEN_BEDROCK): sent as a bearer token, nothing to sign;
//   - an AWS access key and secret (and a session token, for temporary ones): each request is signed with
//     Signature Version 4, written out here so the AWS SDK, which is huge, is not needed.
//
// Replies arrive whole, not word by word: Converse streams in AWS's binary event format, which is not worth a
// decoder for what a chat needs. A streaming caller is handed the text in one piece.
type Bedrock struct {
	BaseURL      string // https://bedrock-runtime.<region>.amazonaws.com
	Region       string
	APIKey       string // a Bedrock API key; empty to sign with the access key below
	AccessKey    string
	SecretKey    string
	SessionToken string
	MaxTokens    int
	NoVision     bool
	HTTP         *http.Client
	Now          func() time.Time
}

// BedrockBaseURL is the runtime endpoint of a region.
func BedrockBaseURL(region string) string {
	if region == "" {
		return ""
	}
	return "https://bedrock-runtime." + region + ".amazonaws.com"
}

func NewBedrock(s Spec) (*Bedrock, error) {
	b := &Bedrock{
		BaseURL: strings.TrimRight(s.BaseURL, "/"), Region: s.Region, APIKey: s.APIKey,
		AccessKey: s.AccessKey, SecretKey: s.SecretKey, SessionToken: s.SessionToken,
		MaxTokens: s.MaxTokens, NoVision: s.NoVision, HTTP: newHTTPClient(), Now: time.Now,
	}
	if b.BaseURL == "" {
		b.BaseURL = BedrockBaseURL(s.Region)
	}
	switch {
	case b.BaseURL == "":
		return nil, errors.New("Bedrock needs a region: set region in the profile, or AWS_REGION")
	case b.APIKey == "" && (b.AccessKey == "" || b.SecretKey == ""):
		return nil, errors.New("Bedrock needs a sign-in: a Bedrock API key (AWS_BEARER_TOKEN_BEDROCK), or AWS_ACCESS_KEY_ID with AWS_SECRET_ACCESS_KEY")
	}
	if b.Region == "" { // a custom address with no region: the signature needs one
		if p := strings.Split(strings.TrimPrefix(strings.TrimPrefix(b.BaseURL, "https://"), "http://"), "."); len(p) > 2 && p[0] == "bedrock-runtime" {
			b.Region = p[1]
		}
	}
	if b.APIKey == "" && b.Region == "" {
		return nil, errors.New("Bedrock needs a region to sign requests: set region in the profile, or AWS_REGION")
	}
	return b, nil
}

// The Converse wire format.

type bdBlock struct {
	Text       string        `json:"text,omitempty"`
	Image      *bdImage      `json:"image,omitempty"`
	ToolUse    *bdToolUse    `json:"toolUse,omitempty"`
	ToolResult *bdToolResult `json:"toolResult,omitempty"`
}

type bdImage struct {
	Format string `json:"format"`
	Source struct {
		Bytes string `json:"bytes"` // base64
	} `json:"source"`
}

type bdToolUse struct {
	ToolUseID string          `json:"toolUseId"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
}

type bdToolResult struct {
	ToolUseID string    `json:"toolUseId"`
	Content   []bdBlock `json:"content"`
}

type bdMessage struct {
	Role    string    `json:"role"`
	Content []bdBlock `json:"content"`
}

type bdRequest struct {
	System          []bdBlock    `json:"system,omitempty"`
	Messages        []bdMessage  `json:"messages"`
	InferenceConfig *bdInference `json:"inferenceConfig,omitempty"`
	ToolConfig      *bdTools     `json:"toolConfig,omitempty"`
}

type bdInference struct {
	MaxTokens int `json:"maxTokens"`
}

type bdTools struct {
	Tools []bdToolDef `json:"tools"`
}

type bdToolDef struct {
	ToolSpec struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		InputSchema struct {
			JSON json.RawMessage `json:"json"`
		} `json:"inputSchema"`
	} `json:"toolSpec"`
}

type bdResponse struct {
	Output struct {
		Message bdMessage `json:"message"`
	} `json:"output"`
	StopReason string `json:"stopReason"`
	Usage      struct {
		InputTokens  int `json:"inputTokens"`
		OutputTokens int `json:"outputTokens"`
	} `json:"usage"`
	Message string `json:"message"` // an error body
}

func (b *Bedrock) Chat(ctx context.Context, req Request) (Message, error) {
	body := bdRequest{}
	body.System, body.Messages = toBedrock(req.Messages, b.NoVision)
	body.InferenceConfig = &bdInference{MaxTokens: b.MaxTokens}
	if body.InferenceConfig.MaxTokens <= 0 {
		body.InferenceConfig.MaxTokens = defaultMaxTokens
	}
	if len(req.Tools) > 0 {
		body.ToolConfig = &bdTools{}
		for _, t := range req.Tools {
			var d bdToolDef
			d.ToolSpec.Name, d.ToolSpec.Description = t.Name, t.Description
			d.ToolSpec.InputSchema.JSON = t.Parameters
			if len(t.Parameters) == 0 {
				d.ToolSpec.InputSchema.JSON = json.RawMessage(`{"type":"object"}`)
			}
			body.ToolConfig.Tools = append(body.ToolConfig.Tools, d)
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Message{}, err
	}

	// The model id goes in the path, with its colons (and an ARN's slashes) escaped.
	wirePath := "/model/" + awsEncode(req.Model) + "/converse"
	endpoint := b.BaseURL + wirePath
	headers := map[string]string{}
	if b.APIKey != "" {
		headers["Authorization"] = "Bearer " + b.APIKey
	} else {
		u, err := url.Parse(endpoint)
		if err != nil {
			return Message{}, err
		}
		id := sigV4{AccessKey: b.AccessKey, SecretKey: b.SecretKey, SessionToken: b.SessionToken, Region: b.Region, Service: "bedrock"}
		for k, v := range id.sign(b.Now(), http.MethodPost, u.Host, wirePath, map[string]string{"content-type": "application/json"}, payload) {
			headers[k] = v
		}
	}
	return roundTrip(ctx, b.HTTP, endpoint, headers, payload, req.OnText, parseBedrock,
		func(io.Reader) (Message, error) { return Message{}, errors.New("unexpected stream from Bedrock") })
}

// toBedrock converts the conversation. Converse wants user and assistant turns that strictly alternate, so
// neighbours with the same role are merged, which also puts all the tool results for one assistant turn in one message.
func toBedrock(msgs []Message, noVision bool) (system []bdBlock, out []bdMessage) {
	add := func(role string, blocks ...bdBlock) {
		if len(blocks) == 0 {
			return
		}
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, blocks...)
			return
		}
		out = append(out, bdMessage{Role: role, Content: blocks})
	}
	images := func(imgs []Image) []bdBlock {
		var bs []bdBlock
		for _, img := range imgs {
			format := strings.TrimPrefix(img.MIME, "image/")
			if format == "jpg" {
				format = "jpeg"
			}
			if noVision || (format != "png" && format != "jpeg" && format != "gif" && format != "webp") {
				bs = append(bs, bdBlock{Text: NoImageNote})
				continue
			}
			im := &bdImage{Format: format}
			im.Source.Bytes = base64.StdEncoding.EncodeToString(img.Data)
			bs = append(bs, bdBlock{Image: im})
		}
		return bs
	}
	for _, m := range msgs {
		switch m.Role {
		case RoleSystem:
			if m.Content != "" {
				system = append(system, bdBlock{Text: m.Content})
			}
		case RoleUser:
			var bs []bdBlock
			if m.Content != "" {
				bs = append(bs, bdBlock{Text: m.Content})
			}
			add("user", append(bs, images(m.Images)...)...)
		case RoleAssistant:
			var bs []bdBlock
			if m.Content != "" {
				bs = append(bs, bdBlock{Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				in := json.RawMessage(tc.Arguments)
				if !json.Valid(in) {
					in = json.RawMessage(`{}`)
				}
				bs = append(bs, bdBlock{ToolUse: &bdToolUse{ToolUseID: tc.ID, Name: tc.Name, Input: in}})
			}
			add("assistant", bs...)
		case RoleTool:
			text := m.Content
			if text == "" {
				text = "(no output)"
			}
			blocks := []bdBlock{{ToolResult: &bdToolResult{ToolUseID: m.ToolCallID, Content: []bdBlock{{Text: text}}}}}
			if imgs := images(m.Images); len(imgs) > 0 {
				// Not every model accepts a picture inside a tool result, so it follows the results as part of the same turn.
				blocks = append(blocks, bdBlock{Text: "Images returned by the tool call above:"})
				blocks = append(blocks, imgs...)
			}
			add("user", blocks...)
		}
	}
	// A conversation must open with a user turn.
	if len(out) > 0 && out[0].Role != "user" {
		out = append([]bdMessage{{Role: "user", Content: []bdBlock{{Text: "(start of conversation)"}}}}, out...)
	}
	return system, out
}

func parseBedrock(raw []byte) (Message, error) {
	var r bdResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return Message{}, fmt.Errorf("decode response: %w", err)
	}
	if r.Message != "" && len(r.Output.Message.Content) == 0 {
		return Message{}, fmt.Errorf("provider error: %s", r.Message)
	}
	out := Message{Role: RoleAssistant, Usage: Usage{In: r.Usage.InputTokens, Out: r.Usage.OutputTokens}}
	var text strings.Builder
	for _, b := range r.Output.Message.Content {
		text.WriteString(b.Text)
		if b.ToolUse != nil {
			args := string(b.ToolUse.Input)
			if args == "" || args == "null" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: b.ToolUse.ToolUseID, Name: b.ToolUse.Name, Arguments: args})
		}
	}
	out.Content = text.String()
	if len(out.ToolCalls) == 0 && out.Content == "" && r.StopReason == "" {
		return Message{}, errors.New("provider returned no content")
	}
	return finalize(out, r.StopReason == "max_tokens", nil)
}

// Signature Version 4.

// awsEncode percent-encodes everything but the unreserved characters, as AWS signing requires.
func awsEncode(s string) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(digits[c>>4])
		b.WriteByte(digits[c&15])
	}
	return b.String()
}

func sha256Hex(p []byte) string {
	h := sha256.Sum256(p)
	return hex.EncodeToString(h[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// sigV4 is an AWS signing identity for one service and region.
type sigV4 struct {
	AccessKey, SecretKey, SessionToken string
	Region, Service                    string
}

// sign returns the headers that authenticate a POST of payload to host and wirePath (already percent-encoded, as
// sent), at time now. Content-Type: application/json is signed along with the host, date and any session token.
// Services other than S3 encode the path a second time in the canonical request, so each "%" becomes "%25".
func (c sigV4) sign(now time.Time, method, host, wirePath string, headers map[string]string, payload []byte) map[string]string {
	now = now.UTC()
	stamp, day := now.Format("20060102T150405Z"), now.Format("20060102")

	signed := map[string]string{"host": host, "x-amz-date": stamp}
	for k, v := range headers {
		signed[strings.ToLower(k)] = strings.TrimSpace(v)
	}
	if c.SessionToken != "" {
		signed["x-amz-security-token"] = c.SessionToken
	}
	names := make([]string, 0, len(signed))
	for k := range signed {
		names = append(names, k)
	}
	slices.Sort(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + signed[k] + "\n")
	}
	signedList := strings.Join(names, ";")

	canonicalPath := strings.ReplaceAll(wirePath, "%", "%25")
	canonical := strings.Join([]string{method, canonicalPath, "", canonHeaders.String(), signedList, sha256Hex(payload)}, "\n")

	scope := day + "/" + c.Region + "/" + c.Service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + sha256Hex([]byte(canonical))

	k := hmacSHA256([]byte("AWS4"+c.SecretKey), day)
	k = hmacSHA256(k, c.Region)
	k = hmacSHA256(k, c.Service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))

	out := map[string]string{
		"X-Amz-Date":    stamp,
		"Authorization": "AWS4-HMAC-SHA256 Credential=" + c.AccessKey + "/" + scope + ", SignedHeaders=" + signedList + ", Signature=" + sig,
	}
	if c.SessionToken != "" {
		out["X-Amz-Security-Token"] = c.SessionToken
	}
	return out
}
