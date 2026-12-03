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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// This file signs in to Google for Vertex AI with nothing but the standard library: a service-account key
// (a JWT signed with its private key, traded for an access token) or the refresh token that
// `gcloud auth application-default login` leaves behind. A token lasts about an hour and is kept until just
// before it ends, so a long chat costs one sign-in, not one per message.

const (
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleScope    = "https://www.googleapis.com/auth/cloud-platform"
	// tokenMargin is how long before a token ends it is replaced.
	tokenMargin = 5 * time.Minute
)

// trustedTokenHost says whether a key file may send its credentials to a host. A key file names the address of its
// own token service; one that names anything but a Google address is refused, so a file from somewhere else cannot
// make Talaria post a signed assertion to a stranger. A variable so a test can point it at a local server.
var trustedTokenHost = func(host string) bool {
	return host == "googleapis.com" || strings.HasSuffix(host, ".googleapis.com")
}

// googleCreds is the part of a Google credentials file Talaria uses.
type googleCreds struct {
	Type         string `json:"type"`
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	TokenURI     string `json:"token_uri"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

// googleTokens hands out access tokens for one credentials file.
type googleTokens struct {
	creds googleCreds
	key   *rsa.PrivateKey // a service account's
	url   string          // the token service
	hc    *http.Client
	now   func() time.Time

	mu  sync.Mutex
	tok string
	end time.Time
}

// newGoogleTokens reads credentials from value: the JSON itself when it starts with "{" (handy where a file is
// awkward, such as a container), otherwise the path of a file. Mistakes are reported now, not at the first message.
func newGoogleTokens(value string) (*googleTokens, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("no Google credentials: set GOOGLE_APPLICATION_CREDENTIALS to the path of a service-account key file")
	}
	raw := []byte(value)
	if !strings.HasPrefix(value, "{") {
		var err error
		if raw, err = os.ReadFile(value); err != nil {
			return nil, fmt.Errorf("the Google credentials file could not be read: %w", err)
		}
	}
	var c googleCreds
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.New("the Google credentials are not valid JSON")
	}
	g := &googleTokens{creds: c, url: c.TokenURI, hc: newHTTPClient(), now: time.Now}
	if g.url == "" {
		g.url = googleTokenURL
	}
	if u, err := url.Parse(g.url); err != nil || u.Scheme != "https" && !(u.Scheme == "http" && isLocal(u.Hostname())) || !trustedTokenHost(u.Hostname()) {
		return nil, fmt.Errorf("the Google credentials name %q as their token service, which is not a Google address: refusing to send anything there", g.url)
	}
	switch c.Type {
	case "service_account":
		block, _ := pem.Decode([]byte(c.PrivateKey))
		if block == nil || c.ClientEmail == "" {
			return nil, errors.New("the service-account key has no usable private_key or client_email")
		}
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("the service-account private key could not be read")
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("the service-account private key is not an RSA key")
		}
		g.key = rk
	case "authorized_user":
		if c.RefreshToken == "" || c.ClientID == "" {
			return nil, errors.New("the gcloud credentials have no refresh_token: run `gcloud auth application-default login` again")
		}
	default:
		return nil, fmt.Errorf("the Google credentials have type %q: use a service-account key or gcloud application-default credentials", c.Type)
	}
	return g, nil
}

func isLocal(host string) bool { return host == "localhost" || host == "127.0.0.1" || host == "::1" }

// Token returns a valid access token, signing in again when the one held is about to end.
func (g *googleTokens) Token(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.tok != "" && g.now().Add(tokenMargin).Before(g.end) {
		return g.tok, nil
	}
	form := url.Values{}
	if g.key != nil {
		assertion, err := g.assertion()
		if err != nil {
			return "", err
		}
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
		form.Set("assertion", assertion)
	} else {
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", g.creds.RefreshToken)
		form.Set("client_id", g.creds.ClientID)
		form.Set("client_secret", g.creds.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.url, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.hc.Do(req)
	if err != nil {
		return "", errors.New("Google's sign-in service could not be reached")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		why := out.Error
		if out.Description != "" {
			why += ": " + out.Description
		}
		if why == "" {
			why = resp.Status
		}
		return "", fmt.Errorf("Google refused the sign-in (%s)", truncate(why, 200))
	}
	g.tok = out.AccessToken
	g.end = g.now().Add(time.Duration(max(out.ExpiresIn, 60)) * time.Second)
	return g.tok, nil
}

// assertion is the signed JWT a service account trades for a token.
func (g *googleTokens) assertion() (string, error) {
	now := g.now().Unix()
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": g.creds.ClientEmail, "scope": googleScope, "aud": g.url, "iat": now, "exp": now + 3600,
	})
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(head) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, g.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("the service-account key could not sign the sign-in request")
	}
	return signing + "." + enc.EncodeToString(sig), nil
}
