// Package webfetch reads one public web page as text: what the agent shows
// the model and what a watch compares. It is read-only, bounded and
// server-side safe: only http and https, no logins in URLs, no private or
// loopback addresses, no numeric-IP tricks, and the host is resolved and
// checked before anything is fetched, and the address actually connected to is
// checked again (so a name that changes its answer cannot reach this machine).
// The rules mirror the browser's own safety checks; keep them in step.
package webfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"talaria/internal/tool"
)

// Limits keep one fetch small and quick.
const (
	// MaxBytes caps the body read: a page is skimmed, not archived.
	MaxBytes = 256 << 10
	// MaxText caps the text returned.
	MaxText = 32 << 10
)

// testAllowPrivate lets the tests use httptest's loopback server.
var testAllowPrivate bool

// privateNets refuses what IsPrivate misses: CGNAT, benchmark, reserved.
func privateNets() []netip.Prefix {
	out := []netip.Prefix{}
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "192.0.0.0/24",
		"198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func privateAddr(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified() || !a.IsValid() {
		return true
	}
	for _, p := range privateNets() {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// checkHost refuses names and addresses that are not public. It mirrors the
// browser's checkHost; keep the two in step.
func checkHost(ctx context.Context, host string) error {
	return checkHostAllow(ctx, host, testAllowPrivate)
}

// checkHostAllow is checkHost with the test allowance made explicit, so a
// redirect can be held to the strict rule even where a test let the first
// address through.
func checkHostAllow(ctx context.Context, host string, allowPrivate bool) error {
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	refuse := fmt.Errorf("%s is on this machine or a private network, which pages are not fetched from", host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || lower == "host.docker.internal" || lower == "metadata.google.internal" ||
		strings.HasSuffix(lower, ".internal") || strings.HasSuffix(lower, ".local") {
		if !allowPrivate {
			return refuse
		}
	}
	for _, r := range lower {
		if r > 127 {
			return fmt.Errorf("%s has characters that are not plain ASCII; use the punycode form (xn--...)", host)
		}
	}
	trimmed := strings.Trim(lower, "[]")
	if a, err := netip.ParseAddr(trimmed); err == nil {
		if !allowPrivate && privateAddr(a) {
			return refuse
		}
		return nil
	}
	if isNumericHost(trimmed) {
		return refuse
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(rctx, lower)
	if err != nil {
		return fmt.Errorf("%s could not be looked up from here (%v), so it cannot be checked and was not fetched", host, err)
	}
	for _, s := range addrs {
		if a, err := netip.ParseAddr(s); err == nil && privateAddr(a) {
			return fmt.Errorf("%s points to %s, which is on this machine or a private network", host, a)
		}
	}
	return nil
}

// isNumericHost reports dotted, decimal, octal or hex numbers, which network
// stacks read as IPv4 addresses (2130706433 is 127.0.0.1).
func isNumericHost(host string) bool {
	if host == "" {
		return false
	}
	all := true
	for _, r := range host {
		if !(r >= '0' && r <= '9' || r == '.' || r == 'x' || r == 'X' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' || r == 'b' || r == 'B' || r == 'o' || r == 'O') {
			all = false
		}
	}
	if !all {
		return false
	}
	if strings.Contains(host, ".") {
		for _, part := range strings.Split(host, ".") {
			if part == "" || !isNumPart(part) {
				return false
			}
		}
		return true
	}
	return isNumPart(host)
}

func isNumPart(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' || r == 'x' || r == 'X') {
			return false
		}
	}
	return true
}

// Fetch returns the page's text. Only public http(s) pages are fetched.
func Fetch(ctx context.Context, raw string) (string, error) {
	body, err := fetchBody(ctx, raw)
	if err != nil {
		return "", err
	}
	return textify(body), nil
}

// fetchBody returns a public page's raw body, with the same address checks as Fetch.
func fetchBody(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not a public web address (give a full http(s) URL)", raw)
	}
	if u.User != nil {
		return nil, errors.New("addresses with a user name or password in them are not fetched: they put a login in the URL")
	}
	if err := checkHost(ctx, u.Hostname()); err != nil {
		return nil, err
	}
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Talaria/1 (watch)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/*;q=0.9,*/*;q=0.1")
	// Every redirect hop is checked again, strictly: a public page must not
	// be able to send the reader on to this machine or a private network.
	client := &http.Client{Transport: transportFor(req), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("the page redirected too many times")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return fmt.Errorf("%q is not a public web address", req.URL.String())
		}
		if req.URL.User != nil {
			return errors.New("a redirect to an address with a login in it is not followed")
		}
		return checkHostAllow(req.Context(), req.URL.Hostname(), false)
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the page could not be read: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("the page answered %s", resp.Status)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		main := strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
		if !strings.HasPrefix(main, "text/") && !strings.Contains(main, "html") && !strings.Contains(main, "xml") && !strings.Contains(main, "json") {
			return nil, fmt.Errorf("only readable pages are fetched, not %s", main)
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxBytes {
		return nil, fmt.Errorf("the page is too big to watch (%d KB at most)", MaxBytes>>10)
	}
	return body, nil
}

// checkedTransport connects only to public addresses. The name was checked before the request, but it is looked up
// again to connect, and a name that answers with a public address the first time and a private one the second
// (DNS rebinding) would otherwise reach this machine or the cloud's metadata service. So the address actually
// dialled is checked as well, for the first request and every redirect.
var checkedTransport = func() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // a proxied fetch goes through transportFor's other branch
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: dialControl}
	tr.DialContext = d.DialContext
	tr.MaxIdleConns = 4
	tr.IdleConnTimeout = 30 * time.Second
	return tr
}()

// dialControl refuses a connection to a private address, whatever name led there.
func dialControl(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("the address %s could not be checked, so it was not connected to", address)
	}
	if !testAllowPrivate && privateAddr(ap.Addr()) {
		return fmt.Errorf("%s is on this machine or a private network, which pages are not fetched from", ap.Addr())
	}
	return nil
}

// transportFor is the checked transport, unless the environment names a proxy for this address: then the proxy
// connects, and only the names are checked here (the proxy is often on a private network itself).
func transportFor(req *http.Request) http.RoundTripper {
	if p, err := http.ProxyFromEnvironment(req); err == nil && p != nil {
		return http.DefaultTransport
	}
	return checkedTransport
}

// hostSet is the sites one conversation has read pages from, or been given in search results.
type hostSet struct {
	mu    sync.Mutex
	hosts map[string]bool
}

func (s *hostSet) add(h string) {
	if h == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hosts == nil {
		s.hosts = map[string]bool{}
	}
	s.hosts[h] = true
}

func (s *hostSet) has(h string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hosts[h]
}

// hostOf is an address's host, lower-case, or "" if it has none.
func hostOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

// sendsOut says whether fetching this address could carry something out of the conversation: after outside content
// has been read, a page can ask for its text (or a file's) to be put in the next address. A site not read from before,
// or any query string, could carry it; reading on at a site already open, from a plain path, is let through, as the
// browser does.
func (s *hostSet) sendsOut(raw json.RawMessage) bool {
	var a struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(a.URL))
	if err != nil || u.Hostname() == "" {
		return true
	}
	return u.RawQuery != "" || !s.has(hostOf(a.URL))
}

// RegisterTools adds the page reader and the search: public pages only. Both bring in text an attacker could have
// written, so after either has run, anything that could send something out asks first; a fetch of a new site or of
// an address with a query string counts as sending out. Call it once per conversation: the sites seen are its own.
func RegisterTools(r *tool.Registry) {
	seen := &hostSet{}
	registerSearch(r, seen)
	r.Register(tool.Tool{
		Untrusted: true,
		Egress:    seen.sendsOut,
		Name:      "web_fetch",
		Description: "Read one public web page as text: headlines, prices, availability. " +
			"Only public http(s) pages; logins, private networks and files are refused. " +
			"Pair with watch_create to be told when the page changes.",
		Schema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"the full page address"}},"required":["url"]}`),
		Run: func(_ context.Context, raw json.RawMessage) (string, error) {
			var a struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", err
			}
			text, err := Fetch(context.Background(), strings.TrimSpace(a.URL))
			if err == nil {
				seen.add(hostOf(a.URL))
			}
			return text, err
		},
	})
}
