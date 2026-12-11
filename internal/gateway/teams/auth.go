// Package teams is a Microsoft Teams gateway, through the Bot Framework: Microsoft calls the web app's public https
// address with each message, every call is checked against Microsoft's signed token before anything is read from it,
// replies go back to the conversation with the app's own token, and an allowlist of people says who is served. It
// serves one-to-one chats with the bot only, as the Slack and Discord gateways serve direct messages.
package teams

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Microsoft's addresses. Tests point the gateway at local servers instead.
const (
	OpenIDURL = "https://login.botframework.com/v1/.well-known/openidconfiguration"
	issuer    = "https://api.botframework.com"
	scope     = "https://api.botframework.com/.default"
	// skew is how far the clocks may differ when a token's times are checked.
	skew = 5 * time.Minute
	// keysFor is how long Microsoft's signing keys are kept before they are fetched again.
	keysFor = 24 * time.Hour
)

// Verifier checks the token Microsoft sends with every call: signed with one of the Bot Framework's published keys, by
// the Bot Framework, for this app, still valid, and naming the same service address the call carries.
type Verifier struct {
	AppID     string
	OpenIDURL string // default OpenIDURL
	HTTP      *http.Client
	Now       func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	tried   time.Time
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func (v *Verifier) client() *http.Client {
	if v.HTTP != nil {
		return v.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// Verify checks the Authorization header of a call whose activity names serviceURL.
func (v *Verifier) Verify(ctx context.Context, header, serviceURL string) error {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || v.AppID == "" {
		return errors.New("no bearer token")
	}
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 {
		return errors.New("not a token")
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &head); err != nil || head.Alg != "RS256" || head.Kid == "" {
		return errors.New("a token not signed the way the Bot Framework signs")
	}
	key, err := v.key(ctx, head.Kid)
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("a token with a broken signature")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return errors.New("a token whose signature does not match")
	}
	var c struct {
		Iss        string          `json:"iss"`
		Aud        json.RawMessage `json:"aud"`
		Exp        float64         `json:"exp"`
		Nbf        float64         `json:"nbf"`
		ServiceURL string          `json:"serviceurl"`
	}
	if err := decodePart(parts[1], &c); err != nil {
		return errors.New("a token whose claims cannot be read")
	}
	now := v.now()
	switch {
	case c.Iss != issuer:
		return fmt.Errorf("a token from %q, not the Bot Framework", c.Iss)
	case !audience(c.Aud, v.AppID):
		return errors.New("a token for another app")
	case c.Exp == 0 || now.After(time.Unix(int64(c.Exp), 0).Add(skew)):
		return errors.New("an expired token")
	case c.Nbf != 0 && now.Add(skew).Before(time.Unix(int64(c.Nbf), 0)):
		return errors.New("a token not valid yet")
	case c.ServiceURL == "" || !sameService(c.ServiceURL, serviceURL):
		return errors.New("a token for another service address than the call names")
	}
	return nil
}

func audience(raw json.RawMessage, app string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == app
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		for _, a := range many {
			if a == app {
				return true
			}
		}
	}
	return false
}

func sameService(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(b, "/"))
}

func decodePart(s string, out any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// key is the signing key named kid, fetching Microsoft's keys when they are old or the key is new to them (at most
// once a minute for an unknown key, so a stream of made-up keys cannot make the gateway hammer Microsoft).
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := v.keys[kid]
	stale := v.now().Sub(v.fetched) > keysFor
	if (k == nil || stale) && v.now().Sub(v.tried) > time.Minute {
		v.tried = v.now()
		if keys, err := v.fetch(ctx); err == nil {
			v.keys, v.fetched = keys, v.now()
			k = keys[kid]
		} else if k == nil {
			return nil, fmt.Errorf("the Bot Framework's keys could not be read: %w", err)
		}
	}
	if k == nil {
		return nil, errors.New("a token signed with a key the Bot Framework does not publish")
	}
	return k, nil
}

func (v *Verifier) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := v.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, u)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	openid := v.OpenIDURL
	if openid == "" {
		openid = OpenIDURL
	}
	var conf struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := v.getJSON(ctx, openid, &conf); err != nil {
		return nil, err
	}
	if u, err := url.Parse(conf.JWKS); err != nil || (u.Scheme != "https" && v.OpenIDURL == "") {
		return nil, errors.New("the key address is not https")
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := v.getJSON(ctx, conf.JWKS, &set); err != nil {
		return nil, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(out) == 0 {
		return nil, errors.New("no keys were published")
	}
	return out, nil
}

// Tokens gets the app's own token, which replies are sent with, from Microsoft's sign-in service, and keeps it until
// shortly before it runs out.
type Tokens struct {
	AppID, Password string
	// Tenant is the app's Microsoft Entra tenant, for a single-tenant app; "" is botframework.com, for a multi-tenant one.
	Tenant string
	URL    string // default Microsoft's token address for the tenant
	HTTP   *http.Client

	mu  sync.Mutex
	tok string
	exp time.Time
}

func (t *Tokens) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tok != "" && time.Until(t.exp) > 2*time.Minute {
		return t.tok, nil
	}
	u := t.URL
	if u == "" {
		tenant := t.Tenant
		if tenant == "" {
			tenant = "botframework.com"
		}
		u = "https://login.microsoftonline.com/" + url.PathEscape(tenant) + "/oauth2/v2.0/token"
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {t.AppID}, "client_secret": {t.Password}, "scope": {scope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := t.HTTP
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("Microsoft's sign-in is not answering: %w", err)
	}
	defer resp.Body.Close()
	var r struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
		Error   string `json:"error_description"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r)
	if resp.StatusCode != http.StatusOK || r.Token == "" {
		msg := r.Error
		if i := strings.IndexByte(msg, '\n'); i > 0 {
			msg = msg[:i]
		}
		return "", fmt.Errorf("Microsoft refused the app's ID and password (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(msg))
	}
	t.tok, t.exp = r.Token, time.Now().Add(time.Duration(r.Expires)*time.Second)
	return t.tok, nil
}
