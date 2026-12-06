package mailbox

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"talaria/internal/tool"
)

// afterData says what the server does once it has the whole message.
type afterData int

const (
	accepts       afterData = iota // 250, and then hangs up without saying goodbye
	refuses                        // 554
	hangsUpAtOnce                  // closes the connection without answering
)

// dataServer is a submission server (TLS from the first byte) that behaves badly after the message.
func dataServer(t *testing.T, after afterData) string {
	t.Helper()
	ts := httptest.NewTLSServer(nil)
	t.Cleanup(ts.Close)
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	old := smtpRootCAs
	smtpRootCAs = pool
	t.Cleanup(func() { smtpRootCAs = old })
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: ts.TLS.Certificates})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r, w := bufio.NewReader(conn), bufio.NewWriter(conn)
				say := func(s string) { w.WriteString(s + "\r\n"); w.Flush() }
				say("220 fake")
				inData := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					if inData {
						if line != "." {
							continue
						}
						switch after {
						case refuses:
							say("554 no thanks")
							inData = false
							continue
						case hangsUpAtOnce:
							return
						}
						say("250 queued")
						return // the message is accepted; the server never answers QUIT
					}
					switch up := strings.ToUpper(line); {
					case strings.HasPrefix(up, "EHLO"):
						say("250 fake")
					case strings.HasPrefix(up, "MAIL FROM:"), strings.HasPrefix(up, "RCPT TO:"):
						say("250 ok")
					case up == "DATA":
						inData = true
						say("354 go")
					default:
						say("500 what")
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

var testMsg = []byte("Subject: hi\r\n\r\nbody\r\n")

// Once the server has said it accepted the message, a failure to say goodbye is not a failed send: the model
// would be told it failed, and send it again.
func TestAcceptedMessageIsASuccessEvenIfGoodbyeFails(t *testing.T) {
	addr := dataServer(t, accepts)
	if err := smtpDeliver(addr, false, nil, "me@example.com", []string{"a@example.com"}, testMsg); err != nil {
		t.Fatalf("the server accepted the message, so this is a success: %v", err)
	}
}

// If the connection is lost before the server answers, the message may be in the recipient's inbox.
func TestLostAnswerAfterTheMessageIsUncertain(t *testing.T) {
	addr := dataServer(t, hangsUpAtOnce)
	err := smtpDeliver(addr, false, nil, "me@example.com", []string{"a@example.com"}, testMsg)
	if err == nil || !tool.IsUncertain(err) {
		t.Fatalf("a lost answer is uncertain, got %v", err)
	}
}

// A server that says no has not taken the message: that is a plain failure, safe to try again.
func TestARefusedMessageIsNotUncertain(t *testing.T) {
	addr := dataServer(t, refuses)
	err := smtpDeliver(addr, false, nil, "me@example.com", []string{"a@example.com"}, testMsg)
	if err == nil || tool.IsUncertain(err) {
		t.Fatalf("a refusal is a definite failure, got %v", err)
	}
}
