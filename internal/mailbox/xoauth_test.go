package mailbox

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"net/smtp"
	"strings"
	"sync"
	"testing"
)

func TestXOAuth2IsTheUserAndTheBearerToken(t *testing.T) {
	if got := xoauth2("me@example.com", "tok"); got != "user=me@example.com\x01auth=Bearer tok\x01\x01" {
		t.Errorf("%q", got)
	}
	raw, _ := base64.StdEncoding.DecodeString(xoauth2IMAP("u", "t"))
	if string(raw) != "user=u\x01auth=Bearer t\x01\x01" {
		t.Errorf("%q", raw)
	}
	proto, first, err := xoauth2Auth{user: "u", token: "t"}.Start(nil)
	if err != nil || proto != "XOAUTH2" || string(first) != "user=u\x01auth=Bearer t\x01\x01" {
		t.Errorf("%q %q %v", proto, first, err)
	}
	// A server's explanation of a refusal is answered with nothing, so it goes on to say no.
	if resp, err := (xoauth2Auth{}).Next([]byte(`{"status":"401"}`), true); err != nil || resp == nil || len(resp) != 0 {
		t.Errorf("%v %v", resp, err)
	}
}

func TestProvidersKnowWhereToSignIn(t *testing.T) {
	g, err := OAuthProviderFor("Google", "")
	if err != nil || g.RedirectHost != "127.0.0.1" || g.Extra.Get("access_type") != "offline" || g.Extra.Get("prompt") != "consent" ||
		!strings.Contains(g.Scope, "mail.google.com") || g.IMAP != "imap.gmail.com:993" || g.SMTP != "smtp.gmail.com:465" || !g.NeedsSecret {
		t.Errorf("%+v %v", g, err)
	}
	m, err := OAuthProviderFor("microsoft", "")
	if err != nil || m.RedirectHost != "localhost" || !strings.Contains(m.AuthURL, "/common/oauth2/v2.0/authorize") ||
		!strings.Contains(m.Scope, "offline_access") || !strings.Contains(m.Scope, "IMAP.AccessAsUser.All") || !strings.Contains(m.Scope, "SMTP.Send") ||
		m.SMTP != "smtp.office365.com:587" || m.NeedsSecret {
		t.Errorf("%+v %v", m, err)
	}
	if m, _ := OAuthProviderFor("microsoft", "contoso.com"); !strings.Contains(m.TokenURL, "/contoso.com/oauth2/v2.0/token") {
		t.Errorf("tenant: %s", m.TokenURL)
	}
	for _, bad := range []string{"a/b", "x?y", "../common", "a b"} {
		if _, err := OAuthProviderFor("microsoft", bad); err == nil {
			t.Errorf("tenant %q was accepted", bad)
		}
	}
	if _, err := OAuthProviderFor("yahoo", ""); err == nil || !strings.Contains(err.Error(), "google") {
		t.Errorf("%v", err)
	}
	for addr, want := range map[string]string{"a@gmail.com": "google", "a@GoogleMail.com": "google", "a@outlook.com": "microsoft", "a@hotmail.com": "microsoft", "a@example.com": "", "nope": ""} {
		if got := GuessAuth(addr); got != want {
			t.Errorf("%s: %q", addr, got)
		}
	}
	if SMTPFor("outlook.office365.com:993") != "smtp.office365.com:587" || SMTPFor("imap.gmail.com:993") != "smtp.gmail.com:465" {
		t.Error("the submission servers")
	}
	if !startTLS("smtp.office365.com:587") || startTLS("smtp.gmail.com:465") {
		t.Error("which port upgrades")
	}
}

func TestOAuthMailboxNeedsNoPassword(t *testing.T) {
	p, _ := OAuthProviderFor("google", "")
	addr, srv, problems, ok := ResolveOAuth("me@example.com", "", p)
	if !ok || len(problems) != 0 || addr != "me@example.com" || srv != "imap.gmail.com:993" {
		t.Errorf("%q %q %v %v", addr, srv, problems, ok)
	}
	if _, _, problems, _ := ResolveOAuth("not an address", "", p); len(problems) == 0 {
		t.Error("a bad address was accepted")
	}
	// The password path still asks for one.
	if _, _, _, problems, _ := Resolve("me@gmail.com", "", ""); len(problems) == 0 {
		t.Error("a password mailbox with no password was accepted")
	}
}

// oauthServer makes the fake IMAP server answer XOAUTH2 the way Google and Microsoft do: the token is checked, and a
// bad one gets the explanation as a continuation and, once that is answered with an empty line, a NO.
func oauthServer(f *fakeIMAP, advertise string, accept func(token string) bool) {
	var pending string
	f.custom = func(w *bufio.Writer, tag, verb, rest string) bool {
		switch verb {
		case "CAPABILITY":
			fmt.Fprintf(w, "* CAPABILITY IMAP4rev1 %s\r\n%s OK done\r\n", advertise, tag)
			return true
		case "LOGIN":
			fmt.Fprintf(w, "%s BAD LOGIN is not what we use here\r\n", tag)
			return true
		case "AUTHENTICATE":
			blob := strings.TrimSpace(strings.TrimPrefix(rest, "XOAUTH2"))
			if blob == "" {
				pending = tag
				fmt.Fprint(w, "+ \r\n")
				return true
			}
			f.checkBlob(w, tag, blob, accept, &pending)
			return true
		}
		return false
	}
	f.rawLine = func(w *bufio.Writer, line string) bool {
		if pending == "" {
			return false
		}
		tag := pending
		pending = ""
		if line == "" { // the empty answer to an explanation: now the server says no
			fmt.Fprintf(w, "%s NO AUTHENTICATE failed.\r\n", tag)
			return true
		}
		f.checkBlob(w, tag, line, accept, &pending)
		return true
	}
}

func (f *fakeIMAP) checkBlob(w *bufio.Writer, tag, blob string, accept func(string) bool, pending *string) {
	raw, _ := base64.StdEncoding.DecodeString(blob)
	tok := strings.TrimSuffix(strings.TrimPrefix(string(raw), "user="+f.user+"\x01auth=Bearer "), "\x01\x01")
	if strings.HasPrefix(string(raw), "user="+f.user+"\x01auth=Bearer ") && accept(tok) {
		fmt.Fprintf(w, "%s OK AUTHENTICATE completed\r\n", tag)
		return
	}
	*pending = tag
	fmt.Fprintf(w, "+ %s\r\n", base64.StdEncoding.EncodeToString([]byte(`{"status":"401","schemes":"Bearer","scope":"https://mail.google.com/"}`)))
}

func TestMailSignsInWithAToken(t *testing.T) {
	for name, advertise := range map[string]string{"on the command line": "AUTH=XOAUTH2 SASL-IR", "when asked": "AUTH=XOAUTH2"} {
		t.Run(name, func(t *testing.T) {
			f, s := newFake(t)
			oauthServer(f, advertise, func(tok string) bool { return tok == "tok-1" })
			s.Password = "" // there is none
			s.Token = func(context.Context) (string, error) { return "tok-1", nil }
			folders, err := s.Folders(context.Background())
			if err != nil || len(folders) == 0 {
				t.Fatalf("%v %v", folders, err)
			}
			vs := strings.Join(verbs(f.commands()), " ")
			if strings.Contains(vs, "LOGIN") || !strings.Contains(vs, "AUTHENTICATE") || !strings.Contains(vs, "LIST") {
				t.Errorf("commands: %s", vs)
			}
		})
	}
}

func TestARefusedTokenIsRenewedOnceAndThenTheOwnerIsToldToSignInAgain(t *testing.T) {
	f, s := newFake(t)
	oauthServer(f, "AUTH=XOAUTH2 SASL-IR", func(tok string) bool { return tok == "fresh" })
	current := "stale"
	var refreshed int
	s.Token = func(context.Context) (string, error) { return current, nil }
	s.Refresh = func(context.Context) error { refreshed++; current = "fresh"; return nil }
	if _, err := s.Folders(context.Background()); err != nil || refreshed != 1 {
		t.Fatalf("a token the server refused was not renewed and retried: %v, refreshed %d", err, refreshed)
	}

	// Renewing does not help: say what to do, and never put the token in the message.
	current = "stale"
	s.Refresh = func(context.Context) error { refreshed++; return nil }
	_, err := s.Folders(context.Background())
	if err == nil || !strings.Contains(err.Error(), "tal email login") || strings.Contains(err.Error(), "stale") {
		t.Errorf("%v", err)
	}

	// The reason a renewal failed is passed on as it is.
	s.Refresh = func(context.Context) error { return errors.New("the sign-in has expired: run `tal email login`") }
	if _, err := s.Folders(context.Background()); err == nil || !strings.Contains(err.Error(), "has expired") {
		t.Errorf("%v", err)
	}
}

func TestOAuthNeedsTheServerToOfferIt(t *testing.T) {
	f, s := newFake(t)
	oauthServer(f, "IMAP4rev1", func(string) bool { return true }) // no AUTH=XOAUTH2
	s.Token = func(context.Context) (string, error) { return "t", nil }
	if _, err := s.Folders(context.Background()); err == nil || !strings.Contains(err.Error(), "does not offer OAuth") {
		t.Errorf("%v", err)
	}
	for _, c := range f.commands() {
		if strings.Contains(c, "AUTHENTICATE") {
			t.Error("a token was sent to a server that does not take it")
		}
	}

	// A token that cannot be had (not signed in) is the error, with its own hint.
	f2, s2 := newFake(t)
	oauthServer(f2, "AUTH=XOAUTH2", func(string) bool { return true })
	s2.Token = func(context.Context) (string, error) { return "", errors.New("not signed in: run `tal email login`") }
	if _, err := s2.Folders(context.Background()); err == nil || !strings.Contains(err.Error(), "tal email login") {
		t.Errorf("%v", err)
	}
}

// fakeSMTP is a submission server for the tests: it can start in TLS or upgrade, and it records what it was sent.
type fakeSMTP struct {
	addr     string
	upgrade  bool
	accept   func(token string) bool
	mu       sync.Mutex
	auth     []string // the AUTH lines, with whether TLS was on
	from     string
	rcpts    []string
	data     string
	plainTLS bool // TLS was on whenever AUTH came
}

func newFakeSMTP(t *testing.T, upgrade bool, accept func(string) bool) (*fakeSMTP, *x509.CertPool) {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	t.Cleanup(ts.Close)
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	cfg := &tls.Config{Certificates: ts.TLS.Certificates}
	var ln net.Listener
	var err error
	if upgrade {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	} else {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", cfg)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeSMTP{addr: ln.Addr().String(), upgrade: upgrade, accept: accept, plainTLS: true}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(conn, cfg)
		}
	}()
	return f, pool
}

func (f *fakeSMTP) handle(conn net.Conn, cfg *tls.Config) {
	defer func() { conn.Close() }()
	secure := !f.upgrade
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	say := func(s string) { w.WriteString(s + "\r\n"); w.Flush() }
	say("220 fake ESMTP")
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				say("250 queued")
				continue
			}
			f.mu.Lock()
			f.data += line + "\n"
			f.mu.Unlock()
			continue
		}
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "EHLO"):
			w.WriteString("250-fake\r\n")
			if f.upgrade && !secure {
				w.WriteString("250-STARTTLS\r\n")
			}
			say("250 AUTH XOAUTH2")
		case up == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(conn, cfg)
			if err := tc.Handshake(); err != nil {
				return
			}
			conn, r, w, secure = tc, bufio.NewReader(tc), bufio.NewWriter(tc), true
		case strings.HasPrefix(up, "AUTH XOAUTH2"):
			f.mu.Lock()
			f.auth = append(f.auth, line)
			f.plainTLS = f.plainTLS && secure
			f.mu.Unlock()
			blob := strings.TrimSpace(line[len("AUTH XOAUTH2"):])
			raw, _ := base64.StdEncoding.DecodeString(blob)
			tok := ""
			if i := strings.Index(string(raw), "auth=Bearer "); i >= 0 {
				tok = strings.TrimSuffix(string(raw)[i+len("auth=Bearer "):], "\x01\x01")
			}
			if f.accept(tok) {
				say("235 2.7.0 Authentication successful")
			} else {
				say("334 " + base64.StdEncoding.EncodeToString([]byte(`{"status":"401"}`)))
				r.ReadString('\n') // the empty answer
				say("535 5.7.8 refused")
			}
		case strings.HasPrefix(up, "MAIL FROM:"):
			f.mu.Lock()
			f.from = line
			f.mu.Unlock()
			say("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			f.mu.Lock()
			f.rcpts = append(f.rcpts, line)
			f.mu.Unlock()
			say("250 ok")
		case up == "DATA":
			inData = true
			say("354 go")
		case up == "QUIT":
			say("221 bye")
			return
		default:
			say("500 what")
		}
	}
}

func TestSMTPSignsInWithATokenOverBothKindsOfTLS(t *testing.T) {
	for name, upgrade := range map[string]bool{"TLS from the start (465)": false, "upgraded (587)": true} {
		t.Run(name, func(t *testing.T) {
			f, pool := newFakeSMTP(t, upgrade, func(tok string) bool { return tok == "good" })
			old := smtpRootCAs
			smtpRootCAs = pool
			t.Cleanup(func() { smtpRootCAs = old })

			msg := []byte("Subject: hi\r\n\r\nbody\r\n")
			err := smtpDeliver(f.addr, upgrade, xoauth2Auth{user: "me@example.com", token: "good"}, "me@example.com", []string{"a@example.com"}, msg)
			if err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.auth) != 1 || !f.plainTLS || !strings.Contains(f.from, "me@example.com") || len(f.rcpts) != 1 || !strings.Contains(f.data, "body") {
				t.Errorf("auth=%v encrypted=%v from=%q rcpts=%v data=%q", f.auth, f.plainTLS, f.from, f.rcpts, f.data)
			}
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(f.auth[0], "AUTH XOAUTH2 "))
			if string(raw) != "user=me@example.com\x01auth=Bearer good\x01\x01" {
				t.Errorf("the sign-in sent %q", raw)
			}
		})
	}
}

func TestSMTPNeverSignsInInTheClear(t *testing.T) {
	// A server on the submission port that does not offer to encrypt gets nothing: not the token, not the message.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var got []string
	var mu sync.Mutex
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		fmt.Fprint(conn, "220 plain\r\n")
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			mu.Lock()
			got = append(got, strings.TrimSpace(l))
			mu.Unlock()
			if strings.HasPrefix(strings.ToUpper(l), "EHLO") {
				fmt.Fprint(conn, "250-plain\r\n250 AUTH XOAUTH2\r\n")
			} else {
				fmt.Fprint(conn, "250 ok\r\n")
			}
		}
	}()
	err = smtpDeliver(ln.Addr().String(), true, xoauth2Auth{user: "u", token: "SECRET"}, "u@example.com", []string{"a@example.com"}, []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "does not offer encryption") {
		t.Errorf("%v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, l := range got {
		if strings.Contains(l, "AUTH") || strings.Contains(l, "MAIL") || strings.Contains(l, "SECRET") {
			t.Errorf("sent in the clear: %q", l)
		}
	}
}

func TestSendUsesTheTokenAndRenewsARefusedOne(t *testing.T) {
	s := &Service{Address: "me@example.com", Server: "imap.example.com:993"}
	var used []string
	s.Token = func(context.Context) (string, error) {
		return map[bool]string{true: "fresh", false: "stale"}[len(used) > 0 && used[len(used)-1] == "stale"], nil
	}
	refreshed := 0
	s.Refresh = func(context.Context) error { refreshed++; return nil }
	s.SendMail = func(_ context.Context, _, user, pass, _ string, _ []string, _ []byte) error {
		used = append(used, pass)
		if pass == "stale" {
			return errAuthRefused
		}
		return nil
	}
	s.TLS = &tls.Config{} // the Sent copy cannot be filed anywhere: that is a note, not a failure
	s.Server = "127.0.0.1:1"
	out, err := s.Send(context.Background(), Outgoing{To: []string{"a@example.com"}, Subject: "hi", Body: "x"})
	if err != nil || !strings.Contains(out, "Sent") {
		t.Fatalf("%v %q", err, out)
	}
	if len(used) != 2 || used[0] != "stale" || used[1] != "fresh" || refreshed != 1 {
		t.Errorf("tokens used %v, refreshed %d", used, refreshed)
	}

	// A refusal that renewing does not cure says how to sign in again, and does not contain the token.
	s.Token = func(context.Context) (string, error) { return "tok-secret", nil }
	s.SendMail = func(context.Context, string, string, string, string, []string, []byte) error { return errAuthRefused }
	_, err = s.Send(context.Background(), Outgoing{To: []string{"a@example.com"}, Subject: "hi", Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "tal email login") || strings.Contains(err.Error(), "tok-secret") {
		t.Errorf("%v", err)
	}
	// Any other failure has the token scrubbed from it.
	s.SendMail = func(context.Context, string, string, string, string, []string, []byte) error {
		return errors.New("trouble near tok-secret here")
	}
	if _, err = s.Send(context.Background(), Outgoing{To: []string{"a@example.com"}, Subject: "hi", Body: "x"}); err == nil || strings.Contains(err.Error(), "tok-secret") {
		t.Errorf("%v", err)
	}
	var _ smtp.Auth = xoauth2Auth{}
}
