package mailbox

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"talaria/internal/tool"
)

// Outgoing is a message to send.
type Outgoing struct {
	From        string
	To, Cc      []string
	Subject     string
	Body        string
	InReplyTo   string
	References  string
	Attachments []SendAttachment
}

// SendAttachment is a file to attach, already read from wherever it is kept.
type SendAttachment struct {
	Name string
	Type string
	Data []byte
}

const maxSendBytes = 20 << 20

func headerSafe(field, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("the %s cannot contain a line break", field)
	}
	return nil
}

// BuildMessage renders an RFC 5322 message: plain text, or multipart/mixed
// with base64 attachments. Header values cannot smuggle extra headers.
func BuildMessage(o Outgoing, now time.Time) ([]byte, error) {
	if len(o.To) == 0 {
		return nil, fmt.Errorf("give at least one recipient")
	}
	for _, f := range []struct{ name, v string }{{"sender", o.From}, {"subject", o.Subject}} {
		if err := headerSafe(f.name, f.v); err != nil {
			return nil, err
		}
	}
	for _, rcpt := range append(append([]string{}, o.To...), o.Cc...) {
		if err := headerSafe("recipient", rcpt); err != nil {
			return nil, err
		}
		if !strings.Contains(rcpt, "@") {
			return nil, fmt.Errorf("%q is not a mail address", rcpt)
		}
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\n", o.From, strings.Join(o.To, ", "))
	if len(o.Cc) > 0 {
		fmt.Fprintf(&b, "Cc: %s\r\n", strings.Join(o.Cc, ", "))
	}
	fmt.Fprintf(&b, "Subject: %s\r\nDate: %s\r\nMessage-ID: <%s@talaria>\r\n", mime.QEncoding.Encode("UTF-8", o.Subject), now.Format(time.RFC1123Z), hex.EncodeToString(id))
	if o.InReplyTo != "" {
		fmt.Fprintf(&b, "In-Reply-To: %s\r\n", o.InReplyTo)
	}
	if o.References != "" {
		fmt.Fprintf(&b, "References: %s\r\n", o.References)
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	body := strings.ReplaceAll(strings.ReplaceAll(o.Body, "\r\n", "\n"), "\n", "\r\n")
	if len(o.Attachments) == 0 {
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n")
	} else {
		boundary := "talaria-" + hex.EncodeToString(id)
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n--%s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", boundary, boundary, body)
		for _, a := range o.Attachments {
			typ := a.Type
			if typ == "" {
				typ = "application/octet-stream"
			}
			fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; name=%q\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary, typ, a.Name, a.Name)
			enc := base64.StdEncoding.EncodeToString(a.Data)
			for len(enc) > 76 {
				b.WriteString(enc[:76] + "\r\n")
				enc = enc[76:]
			}
			b.WriteString(enc + "\r\n")
		}
		b.WriteString("--" + boundary + "--\r\n")
	}
	if len(b.String()) > maxSendBytes {
		return nil, fmt.Errorf("the message is larger than %d MB", maxSendBytes>>20)
	}
	return []byte(b.String()), nil
}

// SMTPFor derives the submission server from the IMAP one: imap.<domain>
// becomes smtp.<domain> on port 465 (implicit TLS), the usual shape. Microsoft's is the exception: smtp.office365.com
// on 587, which starts in the clear and upgrades (STARTTLS).
func SMTPFor(server string) string {
	host, port, err := net.SplitHostPort(server)
	if err != nil {
		host, port = server, "993"
	}
	_ = port
	if strings.EqualFold(host, "outlook.office365.com") {
		return "smtp.office365.com:587"
	}
	if strings.HasPrefix(host, "imap.") {
		host = "smtp." + strings.TrimPrefix(host, "imap.")
	}
	return net.JoinHostPort(host, "465")
}

// errAuthRefused is the SMTP server saying no to the sign-in.
var errAuthRefused = errors.New("the mail server refused the sign-in")

// smtpSend is the real transport with a password: encrypted, plain auth, never without TLS.
func smtpSend(_ context.Context, server, user, pass, from string, to []string, msg []byte) error {
	host, _, err := net.SplitHostPort(server)
	if err != nil {
		return fmt.Errorf("the SMTP server %q is not host:port", server)
	}
	var auth smtp.Auth
	if user != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}
	return smtpDeliver(server, startTLS(server), auth, from, to, msg)
}

// smtpSendOAuth is the real transport with an OAuth access token (XOAUTH2) in place of the password.
func smtpSendOAuth(_ context.Context, server, user, token, from string, to []string, msg []byte) error {
	return smtpDeliver(server, startTLS(server), xoauth2Auth{user: user, token: token}, from, to, msg)
}

// startTLS reports whether a server is reached by upgrading a plain connection (the submission port, 587) rather than
// by TLS from the first byte (465).
func startTLS(server string) bool {
	_, port, err := net.SplitHostPort(server)
	return err == nil && port == "587"
}

// smtpRootCAs replaces the system's trusted roots, for tests.
var smtpRootCAs *x509.CertPool

// smtpDeliver connects with TLS (from the first byte on port 465, by upgrading on 587), signs in if there is an auth,
// and sends one message. It never signs in or sends over a connection that is not encrypted.
func smtpDeliver(server string, upgrade bool, auth smtp.Auth, from string, to []string, msg []byte) error {
	host, _, err := net.SplitHostPort(server)
	if err != nil {
		return fmt.Errorf("the SMTP server %q is not host:port", server)
	}
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: smtpRootCAs}
	var c *smtp.Client
	if upgrade {
		conn, derr := net.DialTimeout("tcp", server, 15*time.Second)
		if derr != nil {
			return fmt.Errorf("could not connect to the mail server %s", server)
		}
		conn.SetDeadline(time.Now().Add(time.Minute))
		if c, err = smtp.NewClient(conn, host); err != nil {
			conn.Close()
			return fmt.Errorf("the mail server did not greet us")
		}
		defer c.Close()
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("the mail server does not offer encryption, so nothing was sent")
		}
		if err := c.StartTLS(cfg); err != nil {
			return fmt.Errorf("the connection to the mail server could not be encrypted")
		}
	} else {
		conn, derr := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", server, cfg)
		if derr != nil {
			return fmt.Errorf("could not connect to the mail server %s", server)
		}
		conn.SetDeadline(time.Now().Add(time.Minute))
		if c, err = smtp.NewClient(conn, host); err != nil {
			conn.Close()
			return fmt.Errorf("the mail server did not greet us")
		}
		defer c.Close()
	}
	if auth != nil {
		if err := c.Auth(auth); err != nil {
			return errAuthRefused
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("the mail server refused the sender: %v", err)
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("the mail server refused %s: %v", rcpt, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("the mail server refused the message")
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("the message could not be written")
	}
	if err := w.Close(); err != nil {
		var refused *textproto.Error
		if errors.As(err, &refused) { // the server answered, and said no
			return fmt.Errorf("the mail server refused the message")
		}
		// The whole message went out and the answer never came, so the server may have accepted it.
		return tool.Uncertain(fmt.Errorf("the connection to the mail server was lost before it said whether it took the message"))
	}
	c.Quit() // the server has accepted the message; a failure to say goodbye does not undo it
	return nil
}

// Send builds, sends and files a copy in Sent (best effort: a filed copy
// failing is reported in the result, not as a failed send).
func (s *Service) Send(ctx context.Context, o Outgoing) (string, error) {
	if s.Address == "" {
		return "", fmt.Errorf("no mailbox is set up")
	}
	if o.From == "" {
		o.From = s.Address
	}
	msg, err := BuildMessage(o, s.now())
	if err != nil {
		return "", err
	}
	send := s.SendMail
	secret := s.secret()
	if s.Token != nil { // OAuth: the access token goes where the password would
		if send == nil {
			send = smtpSendOAuth
		}
		tok, err := s.Token(ctx)
		if err != nil {
			return "", err
		}
		secret = tok
	} else if send == nil {
		send = smtpSend
	}
	server := s.SMTPServer
	if server == "" {
		server = SMTPFor(s.Server)
	}
	rcpts := append(append([]string{}, o.To...), o.Cc...)
	from := o.From
	if addr := addressOnly(from); addr != "" {
		from = addr
	}
	err = send(ctx, server, s.login(), secret, from, rcpts, msg)
	if errors.Is(err, errAuthRefused) && s.Token != nil && s.Refresh != nil {
		// The token may have been revoked or just expired: renew it and try once more.
		if rerr := s.Refresh(ctx); rerr != nil {
			return "", rerr
		}
		tok, terr := s.Token(ctx)
		if terr != nil {
			return "", terr
		}
		secret = tok
		err = send(ctx, server, s.login(), secret, from, rcpts, msg)
	}
	if err != nil {
		if s.Token != nil {
			if errors.Is(err, errAuthRefused) {
				return "", errors.New("the mail server refused the OAuth sign-in: sign in again with `tal email login`, and check that SMTP is allowed for the account (at Microsoft, SMTP AUTH must be enabled by the administrator)")
			}
			return "", scrubSecret(err, secret)
		}
		return "", s.scrubErr(err)
	}
	out := fmt.Sprintf("Sent %q to %s.\n", o.Subject, strings.Join(o.To, ", "))
	if err := s.Append(ctx, "Sent", msg); err != nil {
		out += "Note: the copy for the Sent folder could not be filed: " + scrubText(s, err) + "\n"
	}
	return out, nil
}

func scrubText(s *Service, err error) string {
	if s.Password == "" {
		return err.Error()
	}
	msg := strings.ReplaceAll(err.Error(), s.Password, "<password>")
	if sec := s.secret(); sec != s.Password {
		msg = strings.ReplaceAll(msg, sec, "<password>")
	}
	return msg
}

// addressOnly takes the address out of "Name <a@b>".
func addressOnly(from string) string {
	if i, j := strings.Index(from, "<"), strings.Index(from, ">"); i >= 0 && j > i {
		return from[i+1 : j]
	}
	return strings.TrimSpace(from)
}
