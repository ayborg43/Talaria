package provider

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const modelID = "us.anthropic.claude-sonnet-4-5-20250929-v1:0"

// The expected signatures were made by an independent implementation (Python's hmac and hashlib), and the first two
// are the post-vanilla and get-vanilla cases of AWS's own signature test suite.
func TestSigV4Vectors(t *testing.T) {
	at := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	id := sigV4{AccessKey: "AKIDEXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", Region: "us-east-1", Service: "service"}
	for _, c := range []struct {
		name, method, want string
	}{
		{"post-vanilla", "POST", "5da7c1a2acd57cee7505fc6676e4e544621c30862966e37dddb68e92efbe5d6b"},
		{"get-vanilla", "GET", "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
	} {
		h := id.sign(at, c.method, "example.amazonaws.com", "/", nil, nil)
		if !strings.HasSuffix(h["Authorization"], "Signature="+c.want) || !strings.Contains(h["Authorization"], "SignedHeaders=host;x-amz-date") {
			t.Errorf("%s: %s", c.name, h["Authorization"])
		}
	}

	// A Bedrock request: the model id's colon is escaped once on the wire and again in the canonical path.
	at = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id = sigV4{AccessKey: "AKIDEXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", Region: "us-east-1", Service: "bedrock"}
	body := []byte(`{"messages":[{"role":"user","content":[{"text":"hi"}]}]}`)
	path := "/model/" + awsEncode(modelID) + "/converse"
	if path != "/model/us.anthropic.claude-sonnet-4-5-20250929-v1%3A0/converse" {
		t.Fatalf("path %s", path)
	}
	ct := map[string]string{"content-type": "application/json"}
	h := id.sign(at, "POST", "bedrock-runtime.us-east-1.amazonaws.com", path, ct, body)
	if !strings.HasSuffix(h["Authorization"], "Signature=46d662b58e77e8d6ae94078b58d203c2c9a9d31024bec909e337f292e6ac95c3") {
		t.Errorf("bedrock: %s", h["Authorization"])
	}
	id.SessionToken = "TOKEN123"
	h = id.sign(at, "POST", "bedrock-runtime.us-east-1.amazonaws.com", path, ct, body)
	if !strings.HasSuffix(h["Authorization"], "Signature=301d3241d09450925ab8b31d1ba209ea99aca8cd475c99537ca55fd1bf0333a8") ||
		!strings.Contains(h["Authorization"], "SignedHeaders=content-type;host;x-amz-date;x-amz-security-token") || h["X-Amz-Security-Token"] != "TOKEN123" {
		t.Errorf("bedrock with session token: %+v", h)
	}
}

func bedrockServer(t *testing.T, check func(r *http.Request, body []byte), reply string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		check(r, raw)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
}

const bedrockToolReply = `{"output":{"message":{"role":"assistant","content":[{"text":"On it. "},{"toolUse":{"toolUseId":"t1","name":"shell","input":{"command":"ls"}}}]}},"stopReason":"tool_use","usage":{"inputTokens":12,"outputTokens":7}}`

func TestBedrockBearerKey(t *testing.T) {
	var got bdRequest
	srv := bedrockServer(t, func(r *http.Request, body []byte) {
		if r.URL.EscapedPath() != "/model/us.anthropic.claude-sonnet-4-5-20250929-v1%3A0/converse" {
			t.Errorf("path %s", r.URL.EscapedPath())
		}
		if r.Header.Get("Authorization") != "Bearer brk" || r.Header.Get("X-Amz-Date") != "" {
			t.Errorf("headers %v", r.Header)
		}
		json.Unmarshal(body, &got)
	}, bedrockToolReply)
	defer srv.Close()

	b, err := NewBedrock(Spec{Type: TypeBedrock, BaseURL: srv.URL, Region: "us-east-1", APIKey: "brk", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	var streamed string
	msg, err := b.Chat(context.Background(), Request{
		Model: modelID,
		Messages: []Message{
			{Role: RoleSystem, Content: "be brief"},
			{Role: RoleUser, Content: "list files"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "a", Name: "shell", Arguments: `{"command":"ls"}`}, {ID: "b", Name: "shell", Arguments: `{"command":"pwd"}`}}},
			{Role: RoleTool, ToolCallID: "a", Content: "x.txt"},
			{Role: RoleTool, ToolCallID: "b", Content: "/home"},
		},
		Tools:  []ToolSpec{{Name: "shell", Description: "run", Parameters: json.RawMessage(`{"type":"object"}`)}},
		OnText: func(s string) { streamed += s },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.System) != 1 || got.System[0].Text != "be brief" || got.InferenceConfig.MaxTokens != 100 {
		t.Errorf("system/config: %+v %+v", got.System, got.InferenceConfig)
	}
	// user, assistant, then ONE user turn holding both results: Converse insists on alternation.
	if len(got.Messages) != 3 || got.Messages[2].Role != "user" || len(got.Messages[2].Content) != 2 ||
		got.Messages[2].Content[1].ToolResult == nil || got.Messages[2].Content[1].ToolResult.ToolUseID != "b" {
		t.Errorf("messages: %+v", got.Messages)
	}
	if got.ToolConfig == nil || got.ToolConfig.Tools[0].ToolSpec.Name != "shell" {
		t.Errorf("tool config: %+v", got.ToolConfig)
	}
	if msg.Content != "On it. " || streamed != "On it. " || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "t1" || msg.ToolCalls[0].Arguments != `{"command":"ls"}` {
		t.Errorf("reply: %+v (streamed %q)", msg, streamed)
	}
	if msg.Usage.In != 12 || msg.Usage.Out != 7 {
		t.Errorf("usage %+v", msg.Usage)
	}
}

// What is signed has to be what is sent: the signature is recomputed here from the request as the server received it.
func TestBedrockSignsWhatItSends(t *testing.T) {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	var seen bool
	srv := bedrockServer(t, func(r *http.Request, body []byte) {
		seen = true
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer") {
			t.Error("signed request carried a bearer token")
		}
		id := sigV4{AccessKey: "AK", SecretKey: "SK", SessionToken: "ST", Region: "eu-west-1", Service: "bedrock"}
		want := id.sign(at, r.Method, r.Host, r.URL.EscapedPath(), map[string]string{"content-type": r.Header.Get("Content-Type")}, body)
		if r.Header.Get("Authorization") != want["Authorization"] || r.Header.Get("X-Amz-Date") != "20260304T050607Z" || r.Header.Get("X-Amz-Security-Token") != "ST" {
			t.Errorf("signature differs:\n got %s\nwant %s", r.Header.Get("Authorization"), want["Authorization"])
		}
	}, bedrockToolReply)
	defer srv.Close()

	b, err := NewBedrock(Spec{Type: TypeBedrock, BaseURL: srv.URL, Region: "eu-west-1", AccessKey: "AK", SecretKey: "SK", SessionToken: "ST"})
	if err != nil {
		t.Fatal(err)
	}
	b.Now = func() time.Time { return at }
	if _, err := b.Chat(context.Background(), Request{Model: modelID, Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != nil || !seen {
		t.Fatalf("err %v seen %v", err, seen)
	}
}

func TestBedrockSetupAndErrors(t *testing.T) {
	if _, err := NewBedrock(Spec{APIKey: "k"}); err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("no region: %v", err)
	}
	if _, err := NewBedrock(Spec{Region: "us-east-1"}); err == nil || !strings.Contains(err.Error(), "sign-in") {
		t.Errorf("no credentials: %v", err)
	}
	b, err := NewBedrock(Spec{Region: "us-east-1", APIKey: "k"})
	if err != nil || b.BaseURL != "https://bedrock-runtime.us-east-1.amazonaws.com" {
		t.Errorf("default address: %v %v", b, err)
	}
	// A custom address with a region in its name is enough to sign with.
	b, err = NewBedrock(Spec{BaseURL: "https://bedrock-runtime.ap-south-1.amazonaws.com", AccessKey: "a", SecretKey: "b"})
	if err != nil || b.Region != "ap-south-1" {
		t.Errorf("region from address: %v %v", b, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"message":"You don't have access to the model with the specified model ID."}`)
	}))
	defer srv.Close()
	b, _ = NewBedrock(Spec{BaseURL: srv.URL, Region: "us-east-1", APIKey: "k"})
	_, err = b.Chat(context.Background(), Request{Model: "m", Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "access to the model") {
		t.Errorf("403: %v", err)
	}
}

func TestBedrockImagesAndOpening(t *testing.T) {
	_, msgs := toBedrock([]Message{
		{Role: RoleAssistant, Content: "I spoke first"},
		{Role: RoleUser, Content: "look", Images: []Image{{MIME: "image/jpg", Data: []byte("x")}, {MIME: "image/bmp", Data: []byte("y")}}},
	}, false)
	if msgs[0].Role != "user" { // a conversation has to open with the user
		t.Fatalf("first turn %+v", msgs[0])
	}
	last := msgs[len(msgs)-1].Content
	if last[1].Image == nil || last[1].Image.Format != "jpeg" || last[1].Image.Source.Bytes != base64.StdEncoding.EncodeToString([]byte("x")) || last[2].Text != NoImageNote {
		t.Errorf("images: %+v", last)
	}
	_, msgs = toBedrock([]Message{{Role: RoleUser, Content: "look", Images: []Image{{MIME: "image/png", Data: []byte("x")}}}}, true)
	if msgs[0].Content[1].Text != NoImageNote {
		t.Errorf("no-vision: %+v", msgs[0].Content)
	}
}

func TestAzure(t *testing.T) {
	var path, query, key, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query, key, auth = r.URL.Path, r.URL.RawQuery, r.Header.Get("api-key"), r.Header.Get("Authorization")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`)
	}))
	defer srv.Close()

	for _, c := range []struct{ base, version, wantQuery string }{
		{srv.URL, "", "api-version=" + azureDefaultVersion},
		{srv.URL + "/openai", "2025-01-01-preview", "api-version=2025-01-01-preview"},
	} {
		p, err := New(Spec{Type: TypeAzure, BaseURL: c.base, APIKey: "azk", APIVersion: c.version})
		if err != nil {
			t.Fatal(err)
		}
		msg, err := p.Chat(context.Background(), Request{Model: "my deploy", Messages: []Message{{Role: RoleUser, Content: "hi"}}})
		if err != nil || msg.Content != "hi" {
			t.Fatalf("%v %+v", err, msg)
		}
		if path != "/openai/deployments/my deploy/chat/completions" || query != c.wantQuery || key != "azk" || auth != "" {
			t.Errorf("path=%q query=%q key=%q auth=%q", path, query, key, auth)
		}
	}
	if _, err := New(Spec{Type: TypeAzure}); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Errorf("no address: %v", err)
	}
}

// serviceAccountJSON makes a credentials file with a fresh key, pointing at tokenURI.
func serviceAccountJSON(t *testing.T, tokenURI string) (string, *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	raw, _ := json.Marshal(map[string]string{"type": "service_account", "client_email": "bot@proj.iam.gserviceaccount.com", "private_key": pemKey, "token_uri": tokenURI})
	return string(raw), &key.PublicKey
}

func trustLocalTokens(t *testing.T) {
	t.Helper()
	old := trustedTokenHost
	trustedTokenHost = func(h string) bool { return h == "127.0.0.1" || old(h) }
	t.Cleanup(func() { trustedTokenHost = old })
}

func TestGoogleServiceAccountToken(t *testing.T) {
	trustLocalTokens(t)
	var calls atomic.Int32
	var pub *rsa.PublicKey
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		r.ParseForm()
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Errorf("grant %q", r.Form.Get("grant_type"))
		}
		parts := strings.Split(r.Form.Get("assertion"), ".")
		if len(parts) != 3 {
			t.Fatalf("assertion %q", r.Form.Get("assertion"))
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
			t.Errorf("signature does not verify: %v", err)
		}
		var claims map[string]any
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		json.Unmarshal(raw, &claims)
		if claims["iss"] != "bot@proj.iam.gserviceaccount.com" || claims["scope"] != googleScope || !strings.HasPrefix(claims["aud"].(string), "http://127.0.0.1") {
			t.Errorf("claims %v", claims)
		}
		io.WriteString(w, `{"access_token":"tok`+string(rune('0'+calls.Load()))+`","expires_in":3600}`)
	}))
	defer srv.Close()

	var creds string
	creds, pub = serviceAccountJSON(t, srv.URL+"/token")
	g, err := newGoogleTokens(creds)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	g.now = func() time.Time { return clock }
	a, _ := g.Token(context.Background())
	b, _ := g.Token(context.Background())
	if a != "tok1" || b != "tok1" || calls.Load() != 1 {
		t.Errorf("a token is kept: %q %q after %d calls", a, b, calls.Load())
	}
	clock = clock.Add(56 * time.Minute) // within the margin of its end
	c, err := g.Token(context.Background())
	if err != nil || c != "tok2" || calls.Load() != 2 {
		t.Errorf("a token near its end is replaced: %q %v after %d calls", c, err, calls.Load())
	}
}

func TestGoogleAuthorizedUserToken(t *testing.T) {
	trustLocalTokens(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "rt" || r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != "cs" {
			t.Errorf("form %v", r.Form)
		}
		io.WriteString(w, `{"access_token":"user-tok","expires_in":3599}`)
	}))
	defer srv.Close()
	creds, _ := json.Marshal(map[string]string{"type": "authorized_user", "client_id": "cid", "client_secret": "cs", "refresh_token": "rt", "token_uri": srv.URL})
	g, err := newGoogleTokens(string(creds))
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := g.Token(context.Background()); err != nil || tok != "user-tok" {
		t.Errorf("%q %v", tok, err)
	}
}

func TestGoogleCredentialProblems(t *testing.T) {
	// A key file may not send its credentials to an address that is not Google's.
	raw, _ := serviceAccountJSON(t, "https://attacker.example/token")
	if _, err := newGoogleTokens(raw); err == nil || !strings.Contains(err.Error(), "not a Google address") {
		t.Errorf("foreign token service: %v", err)
	}
	raw, _ = serviceAccountJSON(t, "http://oauth2.googleapis.com/token") // not https
	if _, err := newGoogleTokens(raw); err == nil {
		t.Error("plain http token service accepted")
	}
	for _, bad := range []string{"", "/no/such/file.json", "{not json", `{"type":"external_account"}`, `{"type":"authorized_user"}`} {
		if _, err := newGoogleTokens(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Google saying no is reported in its words, and a refused sign-in leaves nothing cached.
	trustLocalTokens(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`)
	}))
	defer srv.Close()
	raw, _ = serviceAccountJSON(t, srv.URL)
	g, _ := newGoogleTokens(raw)
	if _, err := g.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "Invalid JWT Signature") {
		t.Errorf("refused: %v", err)
	}
}

func TestVertexChat(t *testing.T) {
	trustLocalTokens(t)
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"access_token":"vtx","expires_in":3600}`)
	}))
	defer tokens.Close()
	var path, auth string
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`)
	}))
	defer chat.Close()

	creds, _ := serviceAccountJSON(t, tokens.URL)
	p, err := New(Spec{Type: TypeVertex, BaseURL: chat.URL, APIKey: creds, Project: "proj", Region: "us-central1"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := p.Chat(context.Background(), Request{Model: "google/gemini-2.5-flash", Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil || msg.Content != "hello" || path != "/chat/completions" || auth != "Bearer vtx" {
		t.Errorf("%v %+v path=%q auth=%q", err, msg, path, auth)
	}
	if _, err := New(Spec{Type: TypeVertex, APIKey: creds}); err == nil || !strings.Contains(err.Error(), "project") {
		t.Errorf("no project or region: %v", err)
	}
}

func TestCloudAddressesAndTypes(t *testing.T) {
	for typ, want := range map[string]string{
		TypeBedrock: "https://bedrock-runtime.eu-west-2.amazonaws.com",
	} {
		if got := CloudBaseURL(typ, "eu-west-2", ""); got != want {
			t.Errorf("%s: %s", typ, got)
		}
	}
	if got := CloudBaseURL(TypeVertex, "us-central1", "p1"); got != "https://us-central1-aiplatform.googleapis.com/v1/projects/p1/locations/us-central1/endpoints/openapi" {
		t.Errorf("vertex: %s", got)
	}
	if got := CloudBaseURL(TypeVertex, "global", "p1"); got != "https://aiplatform.googleapis.com/v1/projects/p1/locations/global/endpoints/openapi" {
		t.Errorf("vertex global: %s", got)
	}
	if CloudBaseURL(TypeVertex, "", "p1") != "" || CloudBaseURL(TypeAzure, "r", "p") != "" || CloudBaseURL(TypeOpenAI, "r", "p") != "" {
		t.Error("an address was made without the details for it")
	}
	// A cloud type has no default address, so it can never be mistaken for OpenAI's.
	for _, typ := range []string{TypeAzure, TypeVertex, TypeBedrock} {
		if DefaultBaseURL(typ) != "" || !Cloud(typ) || !Known(typ) {
			t.Errorf("%s", typ)
		}
	}
	if !Known("") || !Known(TypeOpenAI) || Known("gemini") || Cloud(TypeOpenAI) {
		t.Error("Known or Cloud wrong")
	}
	if _, err := ListModels(context.Background(), Spec{Type: TypeBedrock}); err == nil || !strings.Contains(err.Error(), "Bedrock") {
		t.Errorf("listing models: %v", err)
	}
	if u, _ := url.Parse(CloudBaseURL(TypeBedrock, "us-east-1", "")); u.Scheme != "https" {
		t.Error("not https")
	}
}
