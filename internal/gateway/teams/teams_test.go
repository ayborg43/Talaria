package teams

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const appID = "11111111-2222-3333-4444-555555555555"

// microsoft is a stand-in for the Bot Framework: it publishes a signing key, signs tokens, gives the app a token, and
// takes what the bot sends to conversations.
type microsoft struct {
	t    *testing.T
	key  *rsa.PrivateKey
	srv  *httptest.Server
	mu   sync.Mutex
	sent []map[string]any
	auth []string
}

func newMicrosoft(t *testing.T) *microsoft {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m := &microsoft{t: t, key: key}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/openid":
			json.NewEncoder(w).Encode(map[string]string{"jwks_uri": m.srv.URL + "/keys"})
		case r.URL.Path == "/keys":
			e := big.NewInt(int64(key.E)).Bytes()
			json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(e)}}})
		case r.URL.Path == "/token":
			r.ParseForm()
			if r.Form.Get("client_secret") != "pw" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"access_token":"apptoken","expires_in":3600}`))
		case strings.HasPrefix(r.URL.Path, "/v3/conversations/"):
			var a map[string]any
			json.NewDecoder(r.Body).Decode(&a)
			m.mu.Lock()
			m.sent = append(m.sent, a)
			m.auth = append(m.auth, r.Header.Get("Authorization"))
			m.mu.Unlock()
			w.Write([]byte(`{"id":"act-1"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *microsoft) sign(claims map[string]any, kid string) string {
	enc := func(v any) string { raw, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(raw) }
	in := enc(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"}) + "." + enc(claims)
	sum := sha256.Sum256([]byte(in))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, m.key, crypto.SHA256, sum[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (m *microsoft) claims() map[string]any {
	return map[string]any{"iss": "https://api.botframework.com", "aud": appID, "exp": time.Now().Add(time.Hour).Unix(),
		"nbf": time.Now().Add(-time.Minute).Unix(), "serviceurl": m.srv.URL}
}

func TestOnlyATokenTheBotFrameworkSignedForThisAppIsAccepted(t *testing.T) {
	m := newMicrosoft(t)
	v := &Verifier{AppID: appID, OpenIDURL: m.srv.URL + "/openid"}
	ctx := context.Background()
	if err := v.Verify(ctx, "Bearer "+m.sign(m.claims(), "k1"), m.srv.URL+"/"); err != nil {
		t.Fatalf("a good token: %v", err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := &microsoft{key: other}
	for name, tok := range map[string]string{
		"no token":         "",
		"another app":      m.sign(with(m.claims(), "aud", "someone-else"), "k1"),
		"another issuer":   m.sign(with(m.claims(), "iss", "https://evil.example"), "k1"),
		"expired":          m.sign(with(m.claims(), "exp", time.Now().Add(-time.Hour).Unix()), "k1"),
		"no service":       m.sign(with(m.claims(), "serviceurl", ""), "k1"),
		"other service":    m.sign(with(m.claims(), "serviceurl", "https://smba.trafficmanager.net/emea/"), "k1"),
		"unknown key":      m.sign(m.claims(), "k9"),
		"forged signature": forged.sign(m.claims(), "k1"),
	} {
		h := ""
		if tok != "" {
			h = "Bearer " + tok
		}
		if err := v.Verify(ctx, h, m.srv.URL); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if !TrustedService("https://smba.trafficmanager.net/amer/") || TrustedService("https://evil.example/") || TrustedService("http://smba.trafficmanager.net/") {
		t.Fatal("only Microsoft's https service addresses are trusted")
	}
}

func with(c map[string]any, k string, v any) map[string]any { c[k] = v; return c }

func TestASignedMessageIsServedAndTheReplyGoesBackToItsChat(t *testing.T) {
	m := newMicrosoft(t)
	api := &API{Tokens: &Tokens{AppID: appID, Password: "pw", URL: m.srv.URL + "/token"}, Trust: func(s string) bool { return strings.HasPrefix(s, m.srv.URL) }}
	g := &Gateway{API: api, Verifier: &Verifier{AppID: appID, OpenIDURL: m.srv.URL + "/openid"}, Allowed: map[int64]bool{},
		RefsPath: filepath.Join(t.TempDir(), "teams_refs.json")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go g.Run(ctx)
	h := httptest.NewServer(g.Handler())
	defer h.Close()

	aad := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	act := map[string]any{"type": "message", "id": "m1", "serviceUrl": m.srv.URL, "channelId": "msteams", "text": "/whoami",
		"from": map[string]string{"id": "29:x", "name": "Ada", "aadObjectId": aad}, "conversation": map[string]string{"id": "a:conv1", "conversationType": "personal"}}
	post := func(auth string) int {
		raw, _ := json.Marshal(act)
		req, _ := http.NewRequest(http.MethodPost, h.URL, strings.NewReader(string(raw)))
		req.Header.Set("Authorization", auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("Bearer nonsense"); code != http.StatusUnauthorized {
		t.Fatalf("an unsigned call: %d", code)
	}
	if code := post("Bearer " + m.sign(m.claims(), "k1")); code != http.StatusOK {
		t.Fatalf("a signed call: %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		n := len(m.sent)
		m.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("nothing was sent back")
	}
	text, _ := m.sent[len(m.sent)-1]["text"].(string)
	if !strings.Contains(text, aad) || m.auth[0] != "Bearer apptoken" {
		t.Fatalf("the reply tells the person their object ID, sent with the app's token: %q %q", text, m.auth)
	}
	if n, ok := UserNumber(strings.ToUpper(aad)); !ok || n <= 0 {
		t.Fatal("an object ID is a number, whatever its case")
	}
	if _, err := UsersFrom([]string{"U01ABC"}); err == nil {
		t.Fatal("only object IDs go on the allowlist")
	}
}
