package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"talaria/internal/config"
	"talaria/internal/mailbox"
	"talaria/internal/oauth"
	"talaria/internal/vault"
)

type mailSettings struct {
	Address, User, Password, Server string
	// SMTP is the submission server when it is the provider's own; empty means derive it from Server.
	SMTP string
	// OAuth is set when the mailbox signs in with Google or Microsoft rather than an app password.
	OAuth *mailOAuth
}

// mailOAuth is the OAuth sign-in a mailbox uses: the provider, and the client the owner registered with it.
type mailOAuth struct {
	Provider               mailbox.OAuthProvider
	ClientID, ClientSecret string
}

// mailCred is what the mailbox's sign-in is called in the vault. It does not start with "oauth." as an MCP server's
// does, so no server's name can ever collide with it.
const mailCred = "mail.oauth"

// mailSignIn is what the messages tell the owner to run to sign in again.
const mailSignIn = "tal email login"

// mailProviderHook lets a test point a provider at servers of its own. It is nil in a real run.
var mailProviderHook func(*mailbox.OAuthProvider)

// mailOAuthFor reads how the mailbox signs in: nil with no problems when it uses an app password.
func mailOAuthFor(cfg *config.Config, getenv func(string) string) (*mailOAuth, []string) {
	key := cfg.EmailAuth(getenv)
	if key == "" {
		return nil, nil
	}
	p, err := mailbox.OAuthProviderFor(key, cfg.EmailTenant(getenv))
	if err != nil {
		return nil, []string{err.Error()}
	}
	if mailProviderHook != nil {
		mailProviderHook(&p)
	}
	o := &mailOAuth{Provider: p, ClientID: cfg.EmailClientID(getenv), ClientSecret: cfg.EmailClientSecret(getenv)}
	var problems []string
	if o.ClientID == "" {
		problems = append(problems, fmt.Sprintf("email.auth is %s, so a client ID is needed: register Talaria with %s (see the README) and put its ID in email.client_id, or TALARIA_EMAIL_CLIENT_ID", p.Key, p.Label))
	}
	if p.NeedsSecret && o.ClientSecret == "" {
		problems = append(problems, fmt.Sprintf("%s's client has a secret: put it in the variable email.client_secret_env names, or TALARIA_EMAIL_CLIENT_SECRET", p.Label))
	}
	return o, problems
}

// microsoft reports whether the server is Microsoft's, which has mostly turned off password sign-in.
func (m mailSettings) microsoft() bool { return strings.HasSuffix(m.Server, "office365.com:993") }

// mailConfig reads the mailbox from TALARIA_EMAIL (the address), TALARIA_EMAIL_PASSWORD (an app password),
// and optionally TALARIA_EMAIL_SERVER (host or host:port, found from the address for common providers) and
// TALARIA_EMAIL_USER (if the sign-in name is not the address). configured is false when none is set.
// mailConfig reads the mailbox from what Settings saved and the environment:
// what Settings saved wins, so it takes effect, and the environment fills in
// whatever is left empty. configured is false when no mailbox is set up.
func mailConfig(saved config.Email, getenv func(string) string) (m mailSettings, problems []string, configured bool) {
	return mailConfigFor(&config.Config{Email: saved}, getenv)
}

// mailConfigFor is mailConfig for a whole config, which also says whether the mailbox signs in with OAuth.
func mailConfigFor(cfg *config.Config, getenv func(string) string) (m mailSettings, problems []string, configured bool) {
	saved := cfg.Email
	addr, user, pw, server := mailbox.Merge(saved.Address, saved.User, saved.Password, saved.PasswordEnv, saved.Server, getenv)
	if cfg.EmailAuth(getenv) != "" {
		oa, oproblems := mailOAuthFor(cfg, getenv)
		if oa == nil {
			return m, oproblems, true
		}
		raddr, rserver, rproblems, _ := mailbox.ResolveOAuth(addr, server, oa.Provider)
		m = mailSettings{Address: raddr, User: user, Server: rserver, OAuth: oa}
		if server == "" { // the provider's own servers: its submission server goes with its IMAP one
			m.SMTP = oa.Provider.SMTP
		}
		return m, append(oproblems, rproblems...), true
	}
	raddr, rpw, rserver, problems, configured := mailbox.Resolve(addr, pw, server)
	if !configured {
		return m, nil, false
	}
	m.Address, m.Password, m.Server = raddr, rpw, rserver
	m.User = user
	return m, problems, true
}

// mailTokens gives a mailbox that signs in with OAuth its source of tokens, kept in the vault. With no vault the mailbox
// still exists, and says what is missing when it is used.
func mailTokens(v *vault.Vault) (token func(context.Context) (string, error), refresh func(context.Context) error) {
	if v == nil {
		err := errors.New("the mailbox signs in with OAuth, whose tokens are kept in the vault: create it with `tal vault init`, make its passphrase available, then run `" + mailSignIn + "`")
		return func(context.Context) (string, error) { return "", err }, func(context.Context) error { return err }
	}
	src := &oauth.Source{Vault: v, Server: "email", Cred: mailCred, Hint: mailSignIn}
	return src.Token, src.Refresh
}

// buildMailbox makes the mail service, or nil when no mailbox is set up or the settings are wrong. v is the vault the
// OAuth tokens are kept in, if there is one.
func buildMailbox(cfg *config.Config, getenv func(string) string, v *vault.Vault) (*mailbox.Service, []string) {
	m, problems, configured := mailConfigFor(cfg, getenv)
	if !configured {
		return nil, nil
	}
	loc, zp := calendarZone(cfg, getenv)
	problems = append(problems, zp...)
	if len(problems) > len(zp) {
		return nil, problems
	}
	svc := &mailbox.Service{Address: m.Address, User: m.User, Password: m.Password, Server: m.Server, SMTPServer: m.SMTP, Display: loc}
	if m.OAuth != nil {
		svc.Token, svc.Refresh = mailTokens(v)
	}
	return svc, problems
}

// mailSecrets is the app password, so it can be kept out of anything the model sees or that is stored.
func mailSecrets(getenv func(string) string) []string {
	out := []string{}
	if sec := strings.TrimSpace(getenv("TALARIA_EMAIL_CLIENT_SECRET")); sec != "" {
		out = append(out, sec)
	}
	if p := strings.TrimSpace(getenv("TALARIA_EMAIL_PASSWORD")); p != "" {
		out = append(out, p, strings.Join(strings.Fields(p), ""))
	}
	return out
}

// mailEnvDeny names the variables that hold the mailbox's sign-in, so a shell command is not given them.
func mailEnvDeny() []string {
	return []string{"TALARIA_EMAIL", "TALARIA_EMAIL_PASSWORD", "TALARIA_EMAIL_SERVER", "TALARIA_EMAIL_USER",
		"TALARIA_EMAIL_AUTH", "TALARIA_EMAIL_CLIENT_ID", "TALARIA_EMAIL_CLIENT_SECRET", "TALARIA_EMAIL_TENANT"}
}

const emailUsage = "usage: tal email [days] [unread] | tal email folders | tal email read <id> | tal email login [-no-browser] | tal email logout | tal email style [learn | forget]"

// runEmail is `tal email`: list recent mail, or read one message, to check that the mailbox signs in and
// reads correctly. It needs no model and no key, and like the tools it only reads.
func runEmail(ctx context.Context, cfg *config.Config, getenv func(string) string, args []string, out io.Writer) error {
	return runEmailWith(ctx, cfg, getenv, args, out, nil)
}

// runEmailWith is runEmail with the service adjustable, for tests.
func runEmailWith(ctx context.Context, cfg *config.Config, getenv func(string) string, args []string, out io.Writer, adjust func(*mailbox.Service)) error {
	return runEmailVault(ctx, cfg, getenv, nil, args, out, adjust)
}

// runEmailVault is runEmailWith with the vault a mailbox that signs in with OAuth keeps its tokens in.
func runEmailVault(ctx context.Context, cfg *config.Config, getenv func(string) string, v *vault.Vault, args []string, out io.Writer, adjust func(*mailbox.Service)) error {
	svc, problems := buildMailbox(cfg, getenv, v)
	for _, p := range problems {
		fmt.Fprintln(out, "problem:", p)
	}
	if svc == nil {
		return errors.New("no mailbox is set up: set TALARIA_EMAIL to its address and TALARIA_EMAIL_PASSWORD to an app password for it (or email.auth, to sign in with Google or Microsoft)")
	}
	if adjust != nil {
		adjust(svc)
	}
	var text string
	var err error
	switch {
	case len(args) > 0 && args[0] == "folders":
		text, err = svc.FolderList(ctx)
	case len(args) > 0 && args[0] == "read":
		if len(args) != 2 {
			return errors.New(emailUsage)
		}
		id, perr := strconv.ParseInt(args[1], 10, 64)
		if perr != nil {
			return errors.New(emailUsage)
		}
		text, err = svc.Show(ctx, "", id)
	default:
		q := mailbox.Query{}
		for _, a := range args {
			if a == "unread" {
				q.Unread = true
			} else if n, perr := strconv.Atoi(a); perr == nil {
				q.Days = n
			} else {
				return errors.New(emailUsage)
			}
		}
		text, err = svc.List(ctx, q)
	}
	if err != nil {
		return err
	}
	fmt.Fprint(out, text)
	return nil
}

// runEmailLogin is `tal email login` and `tal email logout`: sign in to the mailbox's provider (Google or Microsoft) in
// the browser, keep the tokens in the vault, and prove they work by listing the mailbox's folders.
func runEmailLogin(ctx context.Context, cfg *config.Config, getenv func(string) string, home string, args []string, ask prompter, out io.Writer, deps func(noBrowser bool) connectDeps) error {
	logout := len(args) > 0 && args[0] == "logout"
	fs := flag.NewFlagSet("email login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	noBrowser := fs.Bool("no-browser", false, "print the sign-in address instead of opening it")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return errors.New(emailUsage)
	}
	m, problems, configured := mailConfigFor(cfg, getenv)
	if !configured || m.OAuth == nil && len(problems) == 0 {
		return errors.New("the mailbox does not sign in with OAuth: set email.auth to \"google\" or \"microsoft\" (or TALARIA_EMAIL_AUTH) first")
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	v, err := openVault(cfg, home, ask, nil)
	if errors.Is(err, vault.ErrNoVault) {
		return errors.New("sign-ins are kept in the vault, which does not exist yet: create it with `tal vault init`, then run this again")
	}
	if err != nil {
		return err
	}
	d := deps(*noBrowser)

	if logout {
		c, ok := v.Get(mailCred)
		if !ok {
			return errors.New("the mailbox is not signed in")
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		revoked := oauth.Revoke(cctx, d.hc, c.OAuth)
		if err := v.Remove(mailCred); err != nil {
			return err
		}
		if revoked {
			fmt.Fprintf(out, "signed out of %s, and %s was told to forget the sign-in\n", m.Address, m.OAuth.Provider.Label)
		} else {
			fmt.Fprintf(out, "signed out of %s (%s was not told: remove Talaria under your account's security settings to end the access at once)\n", m.Address, m.OAuth.Provider.Label)
		}
		return nil
	}

	p := m.OAuth.Provider
	login := oauth.Login{HC: d.hc, Out: out, Open: d.open, Paste: d.paste,
		Config: oauth.Config{ClientID: m.OAuth.ClientID, ClientSecret: m.OAuth.ClientSecret}}
	data, err := login.RunProvider(ctx, oauth.Provider{
		AuthorizationEndpoint: p.AuthURL, TokenEndpoint: p.TokenURL, RevocationEndpoint: p.RevokeURL,
		Scope: p.Scope, Extra: p.Extra, RedirectHost: p.RedirectHost,
	})
	if err != nil {
		return err
	}
	if err := oauth.SaveProvider(v, mailCred, p.TokenURL, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nsigned in to %s for %s.\n", p.Label, m.Address)

	// Prove it: sign in to the mail server with what was just kept.
	svc, _ := buildMailbox(cfg, getenv, v)
	if svc == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	folders, err := svc.Folders(cctx)
	if err != nil {
		fmt.Fprintf(out, "but reading the mailbox with it failed: %v\n", err)
		return nil
	}
	fmt.Fprintf(out, "the mailbox answers: %d folders.\n", len(folders))
	return nil
}
