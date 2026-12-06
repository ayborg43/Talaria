package mailbox

import (
	"encoding/base64"
	"errors"
	"net/smtp"
	"net/url"
	"regexp"
	"strings"
)

// OAuthProvider is a mail provider that signs in with OAuth instead of a password: where to send the owner to sign in,
// what to ask for, and which mail servers to use afterwards. Talaria ships no client of its own at either: the owner
// registers one (a Desktop app at Google, a public client at Microsoft) and gives its ID.
type OAuthProvider struct {
	Key, Label                   string
	AuthURL, TokenURL, RevokeURL string
	Scope                        string
	Extra                        url.Values // further parameters of the sign-in request
	RedirectHost                 string     // the name the browser comes back to on this machine
	IMAP, SMTP                   string     // host:port
	NeedsSecret                  bool       // the provider's client has a secret to send with the code
}

// Providers of OAuth sign-in. The keys are what email.auth takes.
const (
	AuthGoogle    = "google"
	AuthMicrosoft = "microsoft"
)

var tenantName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,100}$`)

// OAuthProviderFor returns the provider for an email.auth value. For Microsoft, tenant is "common" (any account),
// "organizations", "consumers", a tenant's domain or its ID; empty means common.
func OAuthProviderFor(key, tenant string) (OAuthProvider, error) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case AuthGoogle:
		return OAuthProvider{
			Key: AuthGoogle, Label: "Google",
			AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token", RevokeURL: "https://oauth2.googleapis.com/revoke",
			Scope: "https://mail.google.com/",
			// Without these Google hands out no refresh token (or only the first time), and the sign-in would end in an hour.
			Extra:        url.Values{"access_type": {"offline"}, "prompt": {"consent"}},
			RedirectHost: "127.0.0.1", IMAP: "imap.gmail.com:993", SMTP: "smtp.gmail.com:465", NeedsSecret: true,
		}, nil
	case AuthMicrosoft:
		tenant = strings.TrimSpace(tenant)
		if tenant == "" {
			tenant = "common"
		}
		if !tenantName.MatchString(tenant) {
			return OAuthProvider{}, errors.New("the Microsoft tenant is \"common\", \"organizations\", \"consumers\", a domain such as example.com, or a tenant ID")
		}
		base := "https://login.microsoftonline.com/" + tenant + "/oauth2/v2.0/"
		return OAuthProvider{
			Key: AuthMicrosoft, Label: "Microsoft",
			AuthURL: base + "authorize", TokenURL: base + "token",
			Scope: "https://outlook.office.com/IMAP.AccessAsUser.All https://outlook.office.com/SMTP.Send offline_access",
			// Microsoft matches a registered http://localhost with any port, and does not match 127.0.0.1 to it.
			RedirectHost: "localhost", IMAP: "outlook.office365.com:993", SMTP: "smtp.office365.com:587",
		}, nil
	}
	return OAuthProvider{}, errors.New(`email.auth is "google" or "microsoft" (leave it out to sign in with an app password)`)
}

// GuessAuth suggests the sign-in for an address, from its domain: "" when it is neither Gmail nor Microsoft's.
func GuessAuth(address string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 {
		return ""
	}
	switch strings.ToLower(address[at+1:]) {
	case "gmail.com", "googlemail.com":
		return AuthGoogle
	case "outlook.com", "hotmail.com", "live.com", "msn.com":
		return AuthMicrosoft
	}
	return ""
}

// xoauth2 is the SASL XOAUTH2 initial response: the user and the bearer token, which Google and Microsoft both accept.
func xoauth2(user, token string) string {
	return "user=" + user + "\x01auth=Bearer " + token + "\x01\x01"
}

// xoauth2IMAP is that response as it is written on an IMAP line.
func xoauth2IMAP(user, token string) string {
	return base64.StdEncoding.EncodeToString([]byte(xoauth2(user, token)))
}

// xoauth2Auth signs in to SMTP with XOAUTH2.
type xoauth2Auth struct{ user, token string }

func (a xoauth2Auth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "XOAUTH2", []byte(xoauth2(a.user, a.token)), nil
}

// Next answers the server's challenge. After a refused token the server sends its reason as a challenge, and the
// protocol wants an empty answer before it will say no; there is never anything else to send.
func (a xoauth2Auth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return []byte{}, nil
	}
	return nil, nil
}
