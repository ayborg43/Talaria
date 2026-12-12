// Package config reads Talaria's optional config file and resolves which
// model provider to use.
//
// Precedence, highest first: command-line flags, environment variables, the
// selected profile in the file, built-in defaults. With no config file,
// Talaria behaves as it always has: an OpenAI-compatible API configured by
// environment variables.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"talaria/internal/agent"
	"talaria/internal/execenv"
	"talaria/internal/guard"
	"talaria/internal/mcp"
	"talaria/internal/provider"
	"talaria/internal/speech"
	"talaria/internal/subagent"
)

// Write saves cfg to path as a JSON file with mode 0600 (replacing any older
// file). It is used by the settings API to keep secrets in the config file.
// The config is validated first, so what is saved always loads; the file is
// synced before the rename, so a crash cannot leave half a config behind.
func Write(path string, cfg *Config) error {
	// Adding the built-ins changes a map, and two saves may come at once: the whole of it is done under the lock.
	liveMu.Lock()
	cfg.addBuiltins() // validation accepts the built-in environments
	err := cfg.validate(path)
	var data []byte
	if err == nil {
		data, err = json.MarshalIndent(cfg, "", "\t")
	}
	liveMu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil { // the rename itself, best effort
		d.Sync()
		d.Close()
	}
	return nil
}

// Profile is one way to reach a model.
// ProfileStrengths are the labels a profile can claim in best_for. The router picks by code (programming) and
// cheap (the quick and light); the rest are for the agent, which reads them when it chooses a model for a task:
// fast, long (very long documents), writing. Vision and reasoning need no label; they are detected.
var ProfileStrengths = []string{"code", "cheap", "fast", "long", "writing"}

type Profile struct {
	Type      string `json:"type,omitempty"`        // "openai" (default), "anthropic", "deepseek", "muse", "azure", "vertex" or "bedrock"
	BaseURL   string `json:"base_url,omitempty"`    // default depends on type
	APIKey    string `json:"api_key,omitempty"`     // prefer api_key_env: keep secrets out of files
	APIKeyEnv string `json:"api_key_env,omitempty"` // name of the environment variable holding the key
	Model     string `json:"model,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"` // anthropic only: per-reply limit
	// Vision says whether the model can see images (screenshots from the
	// browser). On unless set to false; a model that cannot see is told a
	// picture was there and sent text only.
	Vision *bool `json:"vision,omitempty"`
	// BestFor says what the model is good at, so the router can pick it:
	// any of ProfileStrengths ("code", "cheap"). Vision and reasoning are
	// detected from the profile itself.
	BestFor []string `json:"best_for,omitempty"`
	// Notes is a line or two, in the owner's words, on what this model is for ("my free one, fine for summaries").
	// The agent reads it when it chooses a model for a task.
	Notes string `json:"notes,omitempty"`
	// Fallbacks are the profiles tried, in order, when this one is not working. Left out, the shared
	// fallback_profiles of the config apply.
	Fallbacks []string `json:"fallbacks,omitempty"`
	// Thinking turns DeepSeek's thinking mode on or off (the service's default
	// is on); ReasoningEffort is "low", "high" or "max". DeepSeek profiles only.
	Thinking        *bool  `json:"thinking,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Region, Project and APIVersion are for the cloud types. Bedrock and Vertex take a Region ("us-east-1",
	// "us-central1", or "global" for Vertex), Vertex a Project, Azure an APIVersion. Each falls back to the
	// variable that cloud's own tools use (AWS_REGION, GOOGLE_CLOUD_PROJECT, AZURE_OPENAI_API_VERSION, ...).
	Region     string `json:"region,omitempty"`
	Project    string `json:"project,omitempty"`
	APIVersion string `json:"api_version,omitempty"`
}

// ModelPrice is what a profile's model costs, in US dollars for a million tokens sent (In) and received (Out). They are the
// owner's own figures, for the cost shown under Settings; Talaria ships no price list, since prices change.
type ModelPrice struct {
	In  float64 `json:"in"`
	Out float64 `json:"out"`
}

// Price is what a profile's model costs, and whether the owner has said. The implicit profile of a setup with no config
// file is called "default".
func (c *Config) Price(name string) (in, out float64, ok bool) {
	liveMu.RLock()
	defer liveMu.RUnlock()
	p, found := c.Prices[name]
	if !found && c.Profiles[name].Type == provider.TypePhone {
		return 0, 0, true // the phone's own model costs nothing to ask
	}
	return p.In, p.Out, found
}

// liveMu guards what Settings changes while the server runs and background work reads at the same time: prices,
// spending limits and the list of profiles. Go stops the whole process when a map is read while it is written, so a
// price saved during a model call could take the server down.
var liveMu sync.RWMutex

// SetPrice records, or with ok false forgets, what a profile's model costs. The map is replaced, never changed in
// place, so a copy being read or written to the file is never changed under it.
func (c *Config) SetPrice(name string, p ModelPrice, ok bool) {
	liveMu.Lock()
	defer liveMu.Unlock()
	next := make(map[string]ModelPrice, len(c.Prices)+1)
	for k, v := range c.Prices {
		next[k] = v
	}
	if ok {
		next[name] = p
	} else {
		delete(next, name)
	}
	c.Prices = next
}

// SpendLimits are the spending limits, read while background work runs.
func (c *Config) SpendLimits() (day, month float64) {
	liveMu.RLock()
	defer liveMu.RUnlock()
	return c.Limits.SpendPerDay, c.Limits.SpendPerMonth
}

// Parallel is how much background work runs at once, as it is now: it can change while Talaria runs.
func (c *Config) Parallel() int {
	liveMu.RLock()
	defer liveMu.RUnlock()
	return c.Limits.Runs()
}

// SetParallel changes how much background work runs at once, 1 to MaxParallel.
func (c *Config) SetParallel(n int) {
	liveMu.Lock()
	defer liveMu.Unlock()
	c.Limits.Parallel = max(1, min(n, MaxParallel))
}

// SetSpendLimits changes the spending limits.
func (c *Config) SetSpendLimits(day, month float64) {
	liveMu.Lock()
	defer liveMu.Unlock()
	c.Limits.SpendPerDay, c.Limits.SpendPerMonth = day, month
}

// SetProfiles replaces the list of profiles.
func (c *Config) SetProfiles(p map[string]Profile) {
	liveMu.Lock()
	defer liveMu.Unlock()
	c.Profiles = p
}

// Routing is how the model for each message is chosen when the person has not chosen one. The keyword rules always
// apply; these add to them.
type Routing struct {
	// Smart asks a small model to say what a message is, when the keyword rules are not sure. It adds a short wait
	// before the first reply (a couple of seconds at most), and falls back to the rules if the small model is slow.
	Smart bool `json:"smart,omitempty"`
	// Profile is the model that labels messages; left out, one marked cheap, else the default.
	Profile string `json:"profile,omitempty"`
	// Learn lets how replies were received (thumbs, retries, corrections, carrying on) steer the choice. On unless false.
	Learn *bool `json:"learn,omitempty"`
}

// DocSearch is the full-text search the agent has over the person's own files and notes. What Talaria keeps (uploads,
// documents it made) and its notes are always searchable; Folders adds places on this machine, read only.
type DocSearch struct {
	Folders []string `json:"folders,omitempty"`
	// Off turns the search off altogether.
	Off bool `json:"off,omitempty"`
}

// Learning reports whether routing learns from how replies were received.
func (r Routing) Learning() bool { return r.Learn == nil || *r.Learn }

// ChatGateway holds the settings the Telegram and Discord gateways share.
type ChatGateway struct {
	Token        string  `json:"token,omitempty"`
	TokenEnv     string  `json:"token_env,omitempty"`
	AllowedUsers UserIDs `json:"allowed_users,omitempty"`
	// Stream shows replies as they are written, by editing a message in place.
	// On unless set to false.
	Stream *bool `json:"stream,omitempty"`
	// Environments are the execution environments a chat may switch to with
	// /env, besides the one the gateway starts in. Empty (the default) means
	// chats cannot switch. "local", this machine, is allowed only if listed.
	Environments []string `json:"environments,omitempty"`
}

// Telegram holds gateway settings. The TALARIA_TELEGRAM_* environment
// variables override these.
type Telegram = ChatGateway

// StreamReplies reports whether replies are shown as they are written.
func (g ChatGateway) StreamReplies() bool { return g.Stream == nil || *g.Stream }

// token returns the bot token: what Settings saved wins, so it takes effect;
// the environment is the fallback for deployments that set it there.
func (g ChatGateway) token(getenv func(string) string, envVar string) string {
	return secretFrom(g.Token, g.TokenEnv, getenv, envVar)
}

// secretFrom resolves one secret: the value saved in the file, else the variable the service always reads, else the
// variable the file names.
func secretFrom(saved, namedEnv string, getenv func(string) string, envVar string) string {
	if saved != "" {
		return saved
	}
	if v := getenv(envVar); v != "" {
		return v
	}
	if namedEnv != "" {
		if v := getenv(namedEnv); v != "" {
			return v
		}
	}
	return ""
}

// UserIDs is a list of numeric user IDs. In JSON each is a number or, as Discord
// shows them, a string; strings are the safer form, since a long number can be
// rounded by the tools that edit JSON.
type UserIDs []int64

func (u *UserIDs) UnmarshalJSON(raw []byte) error {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("a list of user IDs: %w", err)
	}
	ids := make(UserIDs, 0, len(items))
	for _, it := range items {
		id, err := ParseUserID(strings.Trim(string(it), `"`))
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	*u = ids
	return nil
}

// ParseUserID reads one numeric user ID, as the config file and the allowlist
// environment variables both hold them.
func ParseUserID(text string) (int64, error) {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%q is not a user ID (a positive whole number)", text)
	}
	return id, nil
}

func (u UserIDs) MarshalJSON() ([]byte, error) {
	out := make([]string, len(u))
	for i, id := range u {
		out[i] = strconv.FormatInt(id, 10)
	}
	return json.Marshal(out)
}

// Discord holds the Discord gateway's settings. The TALARIA_DISCORD_*
// environment variables override these.
type Discord = ChatGateway

// Slack holds the Slack gateway's settings. It connects out over Socket Mode, so it needs two tokens: the bot token
// (xoxb-) and an app-level token (xapp-) with the connections:write scope. The TALARIA_SLACK_* environment variables
// are the fallback for each.
type Slack struct {
	Token       string `json:"token,omitempty"`
	TokenEnv    string `json:"token_env,omitempty"`
	AppToken    string `json:"app_token,omitempty"`
	AppTokenEnv string `json:"app_token_env,omitempty"`
	// AllowedUsers are Slack member IDs (U01ABCDEF2G), found under a profile's "Copy member ID".
	AllowedUsers []string `json:"allowed_users,omitempty"`
	// Stream shows replies as they are written, by editing a message in place. On unless set to false.
	Stream       *bool    `json:"stream,omitempty"`
	Environments []string `json:"environments,omitempty"`
}

// StreamReplies reports whether replies are shown as they are written.
func (g Slack) StreamReplies() bool { return g.Stream == nil || *g.Stream }

// Teams is a Microsoft Teams bot, registered in Azure (an Azure Bot with the Teams channel on): its app ID and client
// secret, and its tenant when the app is single-tenant. Microsoft calls the web app's public https address, at
// /teams/messages, with each message.
type Teams struct {
	AppID       string `json:"app_id,omitempty"`
	Password    string `json:"password,omitempty"`
	PasswordEnv string `json:"password_env,omitempty"`
	TenantID    string `json:"tenant_id,omitempty"`
	// AllowedUsers are Microsoft Entra object IDs (GUIDs); the bot says a person's own to anyone who writes /whoami.
	AllowedUsers []string `json:"allowed_users,omitempty"`
	// Stream shows replies as they are written, by editing a message in place. On unless set to false.
	Stream       *bool    `json:"stream,omitempty"`
	Environments []string `json:"environments,omitempty"`
}

// StreamReplies reports whether replies are shown as they are written.
func (g Teams) StreamReplies() bool { return g.Stream == nil || *g.Stream }

// WhatsApp holds the WhatsApp Business Cloud API gateway's settings. Meta calls Talaria's web address with each
// message, so it needs the web app on a public https address. The TALARIA_WHATSAPP_* environment variables are the
// fallback for each.
type WhatsApp struct {
	Token          string `json:"token,omitempty"` // the access token
	TokenEnv       string `json:"token_env,omitempty"`
	PhoneID        string `json:"phone_id,omitempty"` // the phone number ID (not the number)
	AppSecret      string `json:"app_secret,omitempty"`
	AppSecretEnv   string `json:"app_secret_env,omitempty"`
	VerifyToken    string `json:"verify_token,omitempty"` // any string; Meta is told the same one
	VerifyTokenEnv string `json:"verify_token_env,omitempty"`
	// AllowedUsers are phone numbers, with the country code and no plus sign.
	AllowedUsers Phones   `json:"allowed_users,omitempty"`
	Environments []string `json:"environments,omitempty"`
}

// Phones is a list of phone numbers as WhatsApp names its users: digits with the country code. The file may write each
// as a number or a string, and a string may carry the "+" and the spaces people type.
type Phones []int64

// ParsePhone reads one phone number: "+234 801 234 5678", "2348012345678" and so on.
func ParsePhone(text string) (int64, error) {
	trimmed := strings.Trim(strings.TrimSpace(text), `"`)
	if strings.HasPrefix(trimmed, "-") {
		return 0, fmt.Errorf("%q is not a phone number (digits with the country code, like 2348012345678)", text)
	}
	clean := strings.Map(func(r rune) rune {
		if r == '+' || r == ' ' || r == '-' || r == '(' || r == ')' || r == '.' {
			return -1
		}
		return r
	}, trimmed)
	n, err := strconv.ParseInt(clean, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a phone number (digits with the country code, like 2348012345678)", text)
	}
	return n, nil
}

func (p *Phones) UnmarshalJSON(raw []byte) error {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("a list of phone numbers: %w", err)
	}
	out := make(Phones, 0, len(items))
	for _, it := range items {
		n, err := ParsePhone(string(it))
		if err != nil {
			return err
		}
		out = append(out, n)
	}
	*p = out
	return nil
}

func (p Phones) MarshalJSON() ([]byte, error) { return UserIDs(p).MarshalJSON() }

// X holds the X account's settings. The TALARIA_X_* environment variables
// override these. The token is a user-context access token: it reads the
// account's mentions and posts as it.
type X = ChatGateway

// Maps says where the agent's place and route tools get their answers. Both defaults are the free
// OpenStreetMap services (Nominatim and OSRM), which ask for a polite User-Agent and a light touch.
type Maps struct {
	// NominatimURL is the geocoding and search service; default https://nominatim.openstreetmap.org.
	NominatimURL string `json:"nominatim_url,omitempty"`
	// OSRMURL is the routing service; default https://router.project-osrm.org.
	OSRMURL string `json:"osrm_url,omitempty"`
	// AllowPrivate lets the services live on this machine or a private network, for one you host
	// yourself (a local OSRM, say). Off by default, so the fetches cannot reach a service that
	// trusts anything on the network.
	AllowPrivate bool `json:"allow_private,omitempty"`
}

// Calendar is one calendar feed.
type Calendar struct {
	// URLEnv names the environment variable holding the feed's address (https:// or webcal://).
	URLEnv string `json:"url_env,omitempty"`
	// URL is the feed's address itself, kept in this file instead of the
	// environment. One of URL and URLEnv is required.
	URL string `json:"url,omitempty"`
	// AllowPrivate lets the feed be on this machine or a private network, for a calendar you host yourself.
	AllowPrivate bool `json:"allow_private,omitempty"`
	// CalDAVURL, when set, is the CalDAV collection the agent may also write
	// (create, change and delete events), with Username and the password in
	// the variable PasswordEnv names. Without it the calendar is read-only.
	CalDAVURL   string `json:"caldav_url,omitempty"`
	Username    string `json:"username,omitempty"`
	PasswordEnv string `json:"password_env,omitempty"`
}

// Email is the mailbox the agent can read. Values set here win over the
// TALARIA_EMAIL_* environment variables, so what Settings saves applies;
// anything left empty falls back to the environment.
type Email struct {
	Address     string `json:"address,omitempty"`
	User        string `json:"user,omitempty"`   // sign-in name, if not the address
	Server      string `json:"server,omitempty"` // host or host:port; found from the address for common providers
	Password    string `json:"password,omitempty"`
	PasswordEnv string `json:"password_env,omitempty"` // variable holding an app password, instead of pasting it
	// Auth signs in with OAuth instead of an app password: "google" or "microsoft". The owner registers Talaria as
	// an app with the provider and gives its ID (and, at Google, its secret); `tal email login` then signs in and
	// keeps the tokens in the vault. TALARIA_EMAIL_AUTH, _CLIENT_ID, _CLIENT_SECRET and _TENANT fill what is empty.
	Auth            string `json:"auth,omitempty"`
	ClientID        string `json:"client_id,omitempty"`
	ClientSecret    string `json:"client_secret,omitempty"`
	ClientSecretEnv string `json:"client_secret_env,omitempty"`
	Tenant          string `json:"tenant,omitempty"` // Microsoft: "common" (the default), "organizations", "consumers", a domain or a tenant ID
	// LearnStyle lets Talaria read the Sent folder, once a month, to describe how the owner writes (style only: how formal,
	// how long, how they open and sign off) so that drafts sound like them. Off unless the owner turns it on.
	LearnStyle bool `json:"learn_style,omitempty"`
}

// ValidCalendarName reports whether name fits a calendar: lower-case letters,
// digits, - and _ (up to 32), so it survives the name=address pairs too.
func ValidCalendarName(name string) bool {
	return calendarName.MatchString(name)
}

// Ops is the health and metrics endpoint. Off unless Listen is set.
type Ops struct {
	// Listen is host:port, such as "127.0.0.1:9100". An address that is not on this machine needs TokenEnv.
	Listen string `json:"listen,omitempty"`
	// TokenEnv names the environment variable holding a bearer token that /metrics then requires.
	TokenEnv string `json:"token_env,omitempty"`
}

// Limits bound what a runaway client, a loop, or something steering the agent could cost.
type Limits struct {
	// MessagesPerMinute is how fast one chat may give the agent work, a burst of that size included.
	// Default 30; negative removes the limit.
	MessagesPerMinute int `json:"messages_per_minute,omitempty"`
	// ModelCallsPerHour caps requests to the model across everything Talaria runs, jobs and
	// watches included. Default 1000; negative removes the limit.
	ModelCallsPerHour int `json:"model_calls_per_hour,omitempty"`
	// SpendPerDay and SpendPerMonth are the most, in US dollars, that the models may cost in a day and in a calendar
	// month, counted from the prices set per profile (a profile with no price counts as free). Past one, background
	// work (scheduled jobs, tasks, goals, watches, webhooks) is paused until the day or month ends; the owner's own
	// chats carry on. A notice goes out at 80% and at the limit. 0 is no limit.
	SpendPerDay   float64 `json:"spend_per_day,omitempty"`
	SpendPerMonth float64 `json:"spend_per_month,omitempty"`
	// ContextChars is how long a conversation may get, in characters (about four to a token), before its older turns
	// are replaced by a short summary in what the model is sent. The stored conversation stays whole. Default 120000
	// (about 30,000 tokens); 8000 or more; negative turns summarizing off.
	ContextChars int `json:"context_chars,omitempty"`
	// Parallel is how much background work runs at once on each chat service: scheduled jobs, tasks, projects' cards,
	// their planning, reports and chat answers. Each is a whole agent run, so this is what bounds the memory it takes.
	// Default DefaultParallel; 1 to MaxParallel. One chat (a project) may have that many tasks going, no more.
	Parallel int `json:"parallel,omitempty"`
}

// DefaultParallel and MaxParallel are how much background work runs at once when none is set, and the most it may be.
const (
	DefaultParallel = 6
	MaxParallel     = 16
)

// Runs is how much background work runs at once.
func (l Limits) Runs() int {
	switch {
	case l.Parallel <= 0:
		return DefaultParallel
	case l.Parallel > MaxParallel:
		return MaxParallel
	}
	return l.Parallel
}

// MinContextChars is the smallest context_chars the config takes: below it a summary would be larger than what it replaced.
const MinContextChars = 8000

// Context is the effective size past which older turns are summarized; 0 means never.
func (l Limits) Context() int {
	switch {
	case l.ContextChars < 0:
		return 0
	case l.ContextChars == 0:
		return 120_000
	}
	return l.ContextChars
}

// MaxSpend is the largest spending limit the config takes, in dollars.
const MaxSpend = 1_000_000

// Messages is the effective messages-per-minute limit; 0 means none.
func (l Limits) Messages() int {
	switch {
	case l.MessagesPerMinute < 0:
		return 0
	case l.MessagesPerMinute == 0:
		return 30
	}
	return l.MessagesPerMinute
}

// ModelCalls is the effective hourly cap on model requests; 0 means none.
func (l Limits) ModelCalls() int {
	switch {
	case l.ModelCallsPerHour < 0:
		return 0
	case l.ModelCallsPerHour == 0:
		return 1000
	}
	return l.ModelCallsPerHour
}

// Policy holds the permission rules and the activity log's settings.
type Policy struct {
	// Rules say what happens when the agent calls a tool: "allow" (run it),
	// "ask" (run it if the user approves) or "deny" (never). The key is a tool's
	// name, or a name ending in * for a family ("mcp_mail_*"). A tool with no
	// rule does what it always did: write_file, shell and the like ask, the
	// rest run. An exact name beats a family, and a longer family beats a shorter.
	Rules map[string]string `json:"rules,omitempty"`
	// NoRemember lists tools the "always allow" button is not offered for.
	// Unset, it is shell, write_file, skill_save, cron_add, task_start,
	// goal_create, goal_update, watch_create and watch_update; [] offers the
	// button for every tool without a rule.
	NoRemember *[]string `json:"no_remember,omitempty"`
	// SessionRemember lists tools one approval covers for the rest of the
	// conversation. Unset, it is shell and write_file; [] asks about every
	// call, as before. A tool with a rule keeps obeying the rule, flagged
	// calls still ask, and scheduled jobs never get it.
	SessionRemember *[]string `json:"session_remember,omitempty"`
	// Audit keeps the log of tool calls (audit.log). On unless set to false.
	Audit *bool `json:"audit,omitempty"`
	// UntrustedContent says what happens once a conversation has read something from outside (a
	// web page, a mail, a connected service's reply), which may carry instructions meant for the
	// agent: "ask" (the default) makes anything that could send something out, run a command or
	// leave a note behind ask first, even if it would normally run, except where a rule above says
	// "allow"; "off" does not.
	UntrustedContent string `json:"untrusted_content,omitempty"`
	// Permissions says which calls ask the user first. "deletes_and_posts" (the default) asks only before
	// something is deleted or posted on social media, and runs everything else; "strict" also asks before
	// running commands, writing files, changing schedules and the like. In either mode, after outside
	// content has been read, anything that could send something out asks first (see UntrustedContent).
	// Rules above still apply in either.
	Permissions string `json:"permissions,omitempty"`
	// SocialSites are sites to treat as social media besides the usual ones (x.com, facebook.com and so on):
	// on them, clicking or typing in the browser asks, as it may post.
	SocialSites []string `json:"social_sites,omitempty"`
}

// Files holds the upload and download settings.
type Files struct {
	// RetentionHours is how long uploads and generated files live on the
	// server before they are deleted. Default 12, from 1 to 168 hours.
	RetentionHours int `json:"retention_hours,omitempty"`
	// MaxTotalMB caps everything kept, oldest evicted first. Default 100,
	// from 10 to 1024 MB.
	MaxTotalMB int `json:"max_total_mb,omitempty"`
}

// Conversations says how long old chats are kept. Nothing is removed unless a number is set.
type Conversations struct {
	// KeepDays archives a conversation nobody has touched for this many days (7 to 3650; 0 keeps them forever). The main
	// conversation, the open one, channels and conversations with a named agent are never archived this way. One that was
	// archived this way is deleted for good a month later (see GraceDays); one you archived yourself is never deleted.
	KeepDays int `json:"keep_days,omitempty"`
	// HistoryKeepDays forgets the searchable history (what the agent finds with session_search) older than this many days
	// (30 to 3650; 0 keeps it forever). The agent no longer remembers what was said then.
	HistoryKeepDays int `json:"history_keep_days,omitempty"`
}

// GraceDays is how long a conversation archived by the sweep waits before it is deleted, so a mistake can be undone.
const GraceDays = 30

// Permission modes, as written in the config.
const (
	PermissionsDeletesAndPosts = "deletes_and_posts"
	PermissionsStrict          = "strict"
)

// AskMode is which calls ask the user first.
func (p Policy) AskMode() agent.AskMode {
	if p.Permissions == PermissionsStrict {
		return agent.AskRisky
	}
	return agent.AskDestructive
}

// GuardUntrusted reports whether calls that could send something out ask once outside content was read.
func (p Policy) GuardUntrusted() bool { return p.UntrustedContent != "off" }

// AuditEnabled reports whether tool calls are logged.
func (p Policy) AuditEnabled() bool { return p.Audit == nil || *p.Audit }

// Parse validates the rules.
func (p Policy) Parse() (*guard.Policy, error) {
	switch p.Permissions {
	case "", PermissionsDeletesAndPosts, PermissionsStrict:
	default:
		return nil, fmt.Errorf("permissions must be %q or %q, not %q", PermissionsDeletesAndPosts, PermissionsStrict, p.Permissions)
	}
	switch p.UntrustedContent {
	case "", "ask", "off":
	default:
		return nil, fmt.Errorf("untrusted_content must be \"ask\" or \"off\", not %q", p.UntrustedContent)
	}
	var noRemember []string
	if p.NoRemember != nil {
		noRemember = append([]string{}, *p.NoRemember...)
	}
	policy, err := guard.ParsePolicy(p.Rules, noRemember)
	if err != nil {
		return nil, err
	}
	session := guard.DefaultSessionRemember
	if p.SessionRemember != nil {
		session = *p.SessionRemember
	}
	if err := policy.SetSession(session); err != nil {
		return nil, err
	}
	return policy, nil
}

// Browser holds the web browser's settings. The browser tools are on by default
// in the workspace (see `tal workspace`), and off elsewhere unless enabled here.
type Browser struct {
	// Enabled turns the browser tools on or off. Unset, they are on when the
	// environment is the workspace.
	Enabled *bool `json:"enabled,omitempty"`
	// AllowPrivate lets the browser open addresses on this machine and on
	// private networks. Off by default, so a page cannot be used to reach
	// services that trust anything on the network.
	AllowPrivate bool `json:"allow_private,omitempty"`
	// IdleMinutes closes a conversation's tab after this long unused (default 10).
	IdleMinutes int `json:"idle_minutes,omitempty"`
	// Binary is the browser to run, in the environment's own filesystem. Unset,
	// Talaria looks for chromium, chromium-browser or Chrome.
	Binary string `json:"binary,omitempty"`
	// ProfileDir is where the browser keeps cookies and logins, in the
	// environment's filesystem. Unset: /workspace/.browser-profile in the
	// workspace, <home>/browser on this machine, ~/.talaria-browser elsewhere.
	ProfileDir string `json:"profile_dir,omitempty"`
	// NoSandbox turns off Chromium's own sandbox, which cannot run inside most
	// containers. Unset, it is off in any environment but this machine, where
	// the container is the sandbox; it is also off inside Talaria's own
	// container image, which cannot take those privileges.
	NoSandbox *bool `json:"no_sandbox,omitempty"`
}

// Vault says where the passphrase for the encrypted vault of saved logins comes
// from when no one is there to type it (a gateway, a scheduled job). The
// TALARIA_VAULT_PASSPHRASE environment variable takes precedence.
type Vault struct {
	// KeyFile is a file holding the passphrase, readable only by you (mode 0600).
	// `tal vault init -keyfile PATH` makes one.
	KeyFile string `json:"key_file,omitempty"`
}

// Workspace holds the settings `tal workspace up` creates the container with.
type Workspace struct {
	Network string  `json:"network,omitempty"` // a Docker network; "none" gives it no network at all
	Memory  string  `json:"memory,omitempty"`  // default 2g
	CPUs    float64 `json:"cpus,omitempty"`
}

type Config struct {
	DefaultProfile string `json:"default_profile,omitempty"`
	// Conversations says how long old chats are kept.
	Conversations Conversations `json:"conversations,omitzero"`
	// Prices says what each profile's model costs, by profile name (see ModelPrice), so the usage screen can show dollars.
	Prices map[string]ModelPrice `json:"prices,omitempty"`
	// FallbackProfile and FallbackProfiles name the profiles tried, in order, when a model is not working: rate
	// limited, overloaded, unreachable, out of credit, a key refused, a model the service does not have. They apply
	// to every profile that sets no fallbacks of its own, and each profile's own list replaces them.
	FallbackProfile  string   `json:"fallback_profile,omitempty"`
	FallbackProfiles []string `json:"fallback_profiles,omitempty"`
	// NoAutoFallback turns off what happens when no fallbacks are named for a profile: every other profile is tried,
	// the default one first, so a model that is not working never ends the request with an error while another could answer.
	NoAutoFallback bool `json:"no_auto_fallback,omitempty"`
	// Transcription is the speech-to-text service behind the microphone button in the web app.
	Transcription Transcription `json:"transcription,omitzero"`
	// Synthesis is the text-to-speech service that reads replies aloud. Unset, the Read aloud button uses the
	// browser's own voices.
	Synthesis Synthesis `json:"synthesis,omitzero"`
	// RoutineProfile names the profile scheduled prompts (reminders, the morning brief, recipes) run on when they
	// name none, so routine work uses a cheaper model than the chat does. "default" turns that off: they use the
	// chat's own. Left unset, a profile marked cheap in best_for is used if there is one.
	RoutineProfile string             `json:"routine_profile,omitempty"`
	Profiles       map[string]Profile `json:"profiles,omitempty"`
	// Routing says how a model is chosen for each message: see Routing.
	Routing Routing `json:"routing,omitzero"`
	// DocSearch is what the agent may search of the person's own files: see DocSearch.
	DocSearch DocSearch `json:"docsearch,omitzero"`
	Telegram  Telegram  `json:"telegram,omitzero"`
	Discord   Discord   `json:"discord,omitzero"`
	Slack     Slack     `json:"slack,omitzero"`
	WhatsApp  WhatsApp  `json:"whatsapp,omitzero"`
	Teams     Teams     `json:"teams,omitzero"`
	X         X         `json:"x,omitzero"`
	Policy    Policy    `json:"policy,omitzero"`
	Browser   Browser   `json:"browser,omitzero"`
	Workspace Workspace `json:"workspace,omitzero"`
	Vault     Vault     `json:"vault,omitzero"`
	// MCPServers are external tool servers, keyed by a short name.
	MCPServers map[string]mcp.Server `json:"mcp_servers,omitempty"`
	// Environments are places the shell and file tools can run instead of this
	// machine: a Docker container or a remote host over SSH. "local" is built in.
	Environments       map[string]execenv.Spec `json:"environments,omitempty"`
	DefaultEnvironment string                  `json:"default_environment,omitempty"`
	// Subagents bounds the delegate tool: how many run at once and how long each may work.
	Subagents subagent.Limits `json:"subagents,omitzero"`

	Limits Limits `json:"limits,omitzero"`
	// Calendars are read-only calendar feeds the agent can look at, such as the secret iCal address
	// Google Calendar gives each calendar. The address is a secret, so it is kept in an environment
	// variable and the config names it. TALARIA_CALENDARS (name=address pairs) adds more.
	Calendars map[string]Calendar `json:"calendars,omitempty"`
	// Maps lets the agent look up places and plan routes; see Maps. The zero value uses the free
	// OpenStreetMap services.
	Maps Maps `json:"maps,omitzero"`
	// Email is the mailbox the agent can read; see Email. Empty everywhere
	// means no mailbox, same as leaving the TALARIA_EMAIL_* variables unset.
	Email Email `json:"email,omitempty"`
	// Timezone is the zone calendar times are shown in, such as "Africa/Lagos". Default: TALARIA_TIMEZONE, else UTC.
	Timezone string `json:"timezone,omitempty"`
	// Ops serves the gateway's health and metrics for a monitor to poll.
	Ops Ops `json:"ops,omitzero"`
	// Files holds the upload and download settings: what the web app keeps
	// and how long it lives before it is deleted from the server.
	Files Files `json:"files,omitzero"`
	// ProtectedPaths are places the agent's file tools may not read, list or write,
	// besides Talaria's own state and the usual credential directories (~/.ssh, ~/.aws, ...).
	// "~/" means your home directory. Everything below a path is protected too.
	ProtectedPaths []string `json:"protected_paths,omitempty"`

	// Warnings are problems worth telling the user about that did not stop loading.
	Warnings []string `json:"-"`
}

// Path is where the config file lives: $TALARIA_CONFIG, else <home>/config.json.
func Path(home string, getenv func(string) string) string {
	if p := getenv("TALARIA_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(home, "config.json")
}

// Load reads the file. A missing file is not an error: it yields an empty
// config. Unknown fields are rejected so typos do not silently do nothing.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			c := &Config{}
			c.addBuiltins()
			return c, nil
		}
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.addBuiltins()
	if err := c.validate(path); err != nil {
		return nil, err
	}

	if c.hasInlineSecrets() {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("%s holds secrets but other users can read it; run: chmod 600 %s", path, path))
		}
	}
	return &c, nil
}

// validate checks everything a decoded config must satisfy, collecting
// warnings. Write runs it too, so what is saved always loads.
func (c *Config) validate(path string) error {
	var warnings []string
	if k := c.Conversations.KeepDays; k != 0 && (k < 7 || k > 3650) {
		return fmt.Errorf("%s: conversations.keep_days is 0 (keep forever) or 7 to 3650", path)
	}
	if k := c.Conversations.HistoryKeepDays; k != 0 && (k < 30 || k > 3650) {
		return fmt.Errorf("%s: conversations.history_keep_days is 0 (keep forever) or 30 to 3650", path)
	}
	if l := c.Limits; l.SpendPerDay < 0 || l.SpendPerDay > MaxSpend || l.SpendPerMonth < 0 || l.SpendPerMonth > MaxSpend {
		return fmt.Errorf("%s: limits.spend_per_day and limits.spend_per_month are dollars, 0 (no limit) to %d", path, MaxSpend)
	}
	if k := c.Limits.ContextChars; k > 0 && k < MinContextChars {
		return fmt.Errorf("%s: limits.context_chars is at least %d, or negative to turn summarizing off", path, MinContextChars)
	}
	for name, p := range c.Prices {
		if _, ok := c.Profiles[name]; !ok && name != "default" {
			return fmt.Errorf("%s: prices names %q, which is not a profile", path, name)
		}
		if p.In < 0 || p.In > 100000 || p.Out < 0 || p.Out > 100000 {
			return fmt.Errorf("%s: prices for %q are dollars for a million tokens, between 0 and 100000", path, name)
		}
	}
	for _, name := range c.EnvironmentNames() {
		spec := c.Environments[name]
		if err := spec.Validate(name); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		warnings = append(warnings, spec.Warnings(name)...)
	}
	if d := c.DefaultEnvironment; d != "" && d != execenv.LocalName {
		if _, ok := c.Environments[d]; !ok {
			return fmt.Errorf("%s: default_environment %q is not defined (environments: %s)", path, d, c.environmentList())
		}
	}
	for _, svc := range []struct {
		name string
		envs []string
	}{{"telegram", c.Telegram.Environments}, {"discord", c.Discord.Environments}, {"slack", c.Slack.Environments}, {"whatsapp", c.WhatsApp.Environments}, {"teams", c.Teams.Environments}} {
		for _, n := range svc.envs {
			if _, defined := c.Environments[n]; n != execenv.LocalName && !defined {
				return fmt.Errorf("%s: %s.environments lists %q, which is not defined (environments: %s)", path, svc.name, n, c.environmentList())
			}
		}
	}
	for _, name := range c.ProfileNames() {
		if p := c.Profiles[name]; p.BaseURL != "" {
			if u, err := url.Parse(p.BaseURL); err == nil && u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
				warnings = append(warnings, fmt.Sprintf("profile %q reaches its model over plain http to %s: the key and the whole conversation cross the network readable by anyone on the way. Use https", name, u.Hostname()))
			}
		}
		if p := c.Profiles[name]; p.Type == provider.TypeMuse && p.ReasoningEffort == "max" && strings.HasSuffix(p.Model, "-contributor") {
			warnings = append(warnings, fmt.Sprintf("profile %q asks for reasoning_effort \"max\" on %s, which Meta does not offer in Contributor mode: the service will refuse it. Use \"xhigh\" or a standard model", name, p.Model))
		}
		if p := c.Profiles[name]; (p.Type == "" || p.Type == provider.TypeOpenAI) && strings.Contains(p.BaseURL, "api.deepseek.com") {
			warnings = append(warnings, fmt.Sprintf("profile %q reaches DeepSeek as a plain openai profile, which drops the reasoning DeepSeek needs back once tools are used: set \"type\": \"deepseek\"", name))
		}
	}
	for _, n := range append(append([]string{c.FallbackProfile}, c.FallbackProfiles...), c.profileFallbacks()...) {
		if n = strings.TrimSpace(n); n != "" {
			if _, ok := c.Profiles[n]; !ok {
				warnings = append(warnings, fmt.Sprintf("a fallback names the profile %q, which is not defined: it is skipped", n))
			}
		}
	}
	for name, cal := range c.Calendars {
		if !calendarName.MatchString(name) {
			return fmt.Errorf("%s: calendar name %q: use lower-case letters, digits, - and _ (up to 32)", path, name)
		}
		if cal.URL == "" && cal.URLEnv == "" {
			return fmt.Errorf("%s: calendar %q needs url or url_env: the feed's address, or the name of the environment variable holding it", path, name)
		}
	}
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return fmt.Errorf("%s: timezone %q is not a time zone name (such as Africa/Lagos)", path, c.Timezone)
		}
	}
	for _, m := range []struct{ name, raw string }{
		{"maps.nominatim_url", c.Maps.NominatimURL},
		{"maps.osrm_url", c.Maps.OSRMURL},
	} {
		if m.raw == "" {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(m.raw))
		if err != nil || u.Host == "" {
			return fmt.Errorf("%s: %s is not a web address", path, m.name)
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return fmt.Errorf("%s: %s must start with https:// or http://", path, m.name)
		}
		if u.User != nil {
			return fmt.Errorf("%s: %s must not hold a username or password", path, m.name)
		}
	}
	if _, err := c.Policy.Parse(); err != nil {
		return fmt.Errorf("%s: policy: %w", path, err)
	}
	if err := c.Subagents.Validate(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, name := range c.MCPServerNames() {
		srv := c.MCPServers[name]
		if err := srv.Validate(name); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		warnings = append(warnings, srv.Warnings(name)...)
	}
	c.Warnings = warnings
	return nil
}

// addBuiltins adds the environments that need no definition: the workspace,
// unless the file defines its own under that name.
func (c *Config) addBuiltins() {
	if _, ok := c.Environments[execenv.WorkspaceName]; ok {
		return
	}
	if c.Environments == nil {
		c.Environments = map[string]execenv.Spec{}
	}
	c.Environments[execenv.WorkspaceName] = execenv.WorkspaceSpec()
}

func (c *Config) hasInlineSecrets() bool {
	if c.Telegram.Token != "" || c.Discord.Token != "" || c.X.Token != "" || c.Slack.Token != "" || c.Slack.AppToken != "" ||
		c.WhatsApp.Token != "" || c.WhatsApp.AppSecret != "" || c.WhatsApp.VerifyToken != "" {
		return true
	}
	if c.Email.Password != "" || c.Email.ClientSecret != "" {
		return true
	}
	for _, cal := range c.Calendars {
		if cal.URL != "" {
			return true
		}
	}
	for _, p := range c.Profiles {
		if p.APIKey != "" {
			return true
		}
	}
	for _, srv := range c.MCPServers {
		if srv.HasInlineSecret() {
			return true
		}
	}
	for _, e := range c.Environments {
		if e.HasInlineSecret() {
			return true
		}
	}
	return false
}

// EnvironmentNames lists the configured environments, sorted.
func (c *Config) EnvironmentNames() []string {
	names := make([]string, 0, len(c.Environments))
	for n := range c.Environments {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (c *Config) environmentList() string {
	if len(c.Environments) == 0 {
		return "none defined"
	}
	return strings.Join(c.EnvironmentNames(), ", ")
}

// Environment picks where the shell and file tools run: selected (from -env or
// TALARIA_ENV), else default_environment, else this machine. A nil spec means
// this machine.
func (c *Config) Environment(selected string) (name string, spec *execenv.Spec, err error) {
	name = selected
	if name == "" {
		name = c.DefaultEnvironment
	}
	if name == "" || name == execenv.LocalName {
		return execenv.LocalName, nil, nil
	}
	s, ok := c.Environments[name]
	if !ok {
		return "", nil, fmt.Errorf("no environment named %q (environments: %s)", name, c.environmentList())
	}
	return name, &s, nil
}

// MCPServerNames lists the configured MCP servers, sorted.
func (c *Config) MCPServerNames() []string {
	names := make([]string, 0, len(c.MCPServers))
	for n := range c.MCPServers {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Overrides are the values from flags and environment variables that win over
// the file. Empty means "not set".
type Overrides struct {
	// Type forces the provider type ("openai", "anthropic", "deepseek", "muse"), so a deployment can pick
	// one with an environment variable and no config file.
	Type    string
	Profile string
	Model   string
	BaseURL string
	APIKey  string
}

// Resolved is a fully worked-out provider setting.
type Resolved struct {
	Name      string // profile name, "default" when there is no profile
	Type      string
	BaseURL   string
	APIKey    string
	KeySource string // where the key came from, for display; never the key itself
	KeyEnv    string // environment variable to suggest when the key is missing
	Model     string
	MaxTokens int
	NoVision  bool // the model cannot see images
	// Withheld names a key variable that is set but was not used, because this profile points
	// somewhere other than the provider the variable is for.
	Withheld string
	// Thinking and ReasoningEffort are DeepSeek's settings, "" when not set.
	Thinking        string
	ReasoningEffort string
	// The cloud types' account details (see Profile), and the AWS identity Bedrock signs with when it has no API key.
	Region, Project, APIVersion        string
	AccessKey, SecretKey, SessionToken string
}

var calendarName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

var (
	defaultModel = map[string]string{provider.TypeOpenAI: "gpt-4o-mini", provider.TypeAnthropic: "claude-sonnet-5-5", provider.TypeDeepSeek: "deepseek-flash", provider.TypeMuse: "muse-spark-1.3",
		provider.TypeAzure: "gpt-4o-mini", provider.TypeVertex: "google/gemini-2.5-flash", provider.TypeBedrock: "us.anthropic.claude-sonnet-4-5-20250929-v1:0",
		provider.TypePhone: "on-phone"}
	// For Vertex the "key" is the Google credentials file; for Bedrock a Bedrock API key (AWS access keys are read separately).
	defaultKeyEnv = map[string]string{provider.TypeOpenAI: "OPENAI_API_KEY", provider.TypeAnthropic: "ANTHROPIC_API_KEY", provider.TypeDeepSeek: "DEEPSEEK_API_KEY", provider.TypeMuse: "MODEL_API_KEY",
		provider.TypeAzure: "AZURE_OPENAI_API_KEY", provider.TypeVertex: "GOOGLE_APPLICATION_CREDENTIALS", provider.TypeBedrock: "AWS_BEARER_TOKEN_BEDROCK",
		provider.TypePhone: ""}
	// awsKeyEnvs are the variables an AWS identity is read from. They are secrets, so they are listed with the model keys.
	awsKeyEnvs = []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"}
	// cloudHosts are the address endings each cloud type's credentials may be sent to without being named.
	cloudHosts = map[string][]string{
		provider.TypeAzure:   {".azure.com", ".azure.us", ".azure.cn"},
		provider.TypeVertex:  {".googleapis.com"},
		provider.TypeBedrock: {".amazonaws.com", ".amazonaws.com.cn", ".api.aws"},
	}
)

// DefaultKeyEnvs are the variables each provider's key is read from when a profile does not name one.
func DefaultKeyEnvs() []string {
	var out []string
	for _, v := range defaultKeyEnv {
		if v != "" { // the phone's model has no key
			out = append(out, v)
		}
	}
	out = append(out, awsKeyEnvs...)
	slices.Sort(out)
	return out
}

// Resolve picks a profile and applies overrides. It does not check the key;
// call CheckKey before using the result.
func (c *Config) Resolve(o Overrides, getenv func(string) string) (Resolved, error) {
	name := o.Profile
	if name == "" {
		name = c.DefaultProfile
	}
	if name == "" && len(c.Profiles) == 1 {
		for only := range c.Profiles {
			name = only
		}
	}

	explicit := name != ""
	if !explicit {
		name = "default"
	}
	p, found := c.Profiles[name]
	if !found && explicit {
		return Resolved{}, fmt.Errorf("no profile named %q (profiles: %s)", name, c.profileNames())
	}

	typ := p.Type
	if o.Type != "" {
		typ = o.Type
	}
	if typ == "" {
		typ = provider.TypeOpenAI
	}
	if _, known := defaultKeyEnv[typ]; !known {
		return Resolved{}, fmt.Errorf("profile %q: unknown type %q (use %s)", name, typ, provider.TypesText())
	}
	if err := p.validateThinking(name, typ); err != nil {
		return Resolved{}, err
	}

	r := Resolved{
		Name:      name,
		Type:      typ,
		BaseURL:   First(o.BaseURL, p.BaseURL, provider.DefaultBaseURL(typ)),
		Model:     First(o.Model, p.Model, defaultModel[typ]),
		MaxTokens: p.MaxTokens,
		NoVision:  p.Vision != nil && !*p.Vision,
		KeyEnv:    First(p.APIKeyEnv, defaultKeyEnv[typ]),
	}
	if typ == provider.TypeDeepSeek {
		// Whether its models can see pictures is not something the service documents, so say yes only when told.
		r.NoVision = p.Vision == nil || !*p.Vision
		r.ReasoningEffort = p.ReasoningEffort
		if p.Thinking != nil {
			r.Thinking = map[bool]string{true: "enabled", false: "disabled"}[*p.Thinking]
		}
	}

	if provider.Cloud(typ) {
		resolveCloud(&r, p, getenv)
	}

	if typ == provider.TypeMuse {
		r.ReasoningEffort = p.ReasoningEffort // the Muse models see pictures, so images are sent unless the profile says not to
	}

	switch {
	case o.APIKey != "":
		r.APIKey, r.KeySource = o.APIKey, "TALARIA_API_KEY"
	case p.APIKeyEnv != "" && getenv(p.APIKeyEnv) != "":
		r.APIKey, r.KeySource = getenv(p.APIKeyEnv), "$"+p.APIKeyEnv
	case p.APIKey != "":
		r.APIKey, r.KeySource = p.APIKey, "api_key in the config file"
	case p.APIKeyEnv == "" && getenv(defaultKeyEnv[typ]) != "":
		// The usual variable is only sent to the provider it is for. A profile pointed anywhere else
		// (a local server, a proxy, an address from a flag) would otherwise be handed a real key it was never given.
		if keyMayGoTo(typ, r.BaseURL) {
			r.APIKey, r.KeySource = getenv(defaultKeyEnv[typ]), "$"+defaultKeyEnv[typ]
		} else {
			r.Withheld = defaultKeyEnv[typ]
		}
	}
	if typ == provider.TypeBedrock && r.APIKey == "" {
		// No Bedrock API key: sign with an AWS access key, as the AWS tools do.
		if id, secret := getenv("AWS_ACCESS_KEY_ID"), getenv("AWS_SECRET_ACCESS_KEY"); id != "" && secret != "" {
			if keyMayGoTo(typ, r.BaseURL) {
				r.AccessKey, r.SecretKey, r.SessionToken = id, secret, getenv("AWS_SESSION_TOKEN")
				r.KeySource = "$AWS_ACCESS_KEY_ID"
				r.Withheld = ""
			} else {
				r.Withheld = "AWS_ACCESS_KEY_ID"
			}
		}
	}
	return r, nil
}

// keyMayGoTo says whether the usual variable's key may be sent to a profile's address without the profile naming
// the variable. A service with one address gets it only there; a cloud type gets it at that cloud's own addresses
// (which is where its address comes from unless the profile overrides it).
func keyMayGoTo(typ, baseURL string) bool {
	if !provider.Cloud(typ) {
		return sameHost(baseURL, provider.DefaultBaseURL(typ))
	}
	if baseURL == "" {
		return true // no address yet (a region or project is missing): nothing can be sent anywhere, and the check names what is missing
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range cloudHosts[typ] {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// resolveCloud fills in what the cloud types take from an account: the region, project and API version (each from the
// profile, else from the variable the cloud's own tools use), and the address they make.
func resolveCloud(r *Resolved, p Profile, getenv func(string) string) {
	switch r.Type {
	case provider.TypeAzure:
		r.APIVersion = First(p.APIVersion, getenv("AZURE_OPENAI_API_VERSION"))
		if r.BaseURL == "" {
			r.BaseURL = getenv("AZURE_OPENAI_ENDPOINT")
		}
	case provider.TypeVertex:
		r.Region = First(p.Region, getenv("GOOGLE_CLOUD_LOCATION"), getenv("GOOGLE_CLOUD_REGION"))
		r.Project = First(p.Project, getenv("GOOGLE_CLOUD_PROJECT"), getenv("GCLOUD_PROJECT"))
	case provider.TypeBedrock:
		r.Region = First(p.Region, getenv("AWS_REGION"), getenv("AWS_DEFAULT_REGION"))
	}
	if r.BaseURL == "" {
		r.BaseURL = provider.CloudBaseURL(r.Type, r.Region, r.Project)
	}
}

// CheckKey reports a missing API key. Self-hosted OpenAI-compatible servers
// (Ollama, vLLM, ...) need none; the hosted APIs always do.
func (r Resolved) CheckKey() error {
	if provider.Cloud(r.Type) {
		return r.checkCloud()
	}
	hosted := r.Type == provider.TypeAnthropic || strings.Contains(r.BaseURL, "api.openai.com") || strings.Contains(r.BaseURL, "api.deepseek.com") || strings.Contains(r.BaseURL, "api.meta.ai")
	if hosted && r.APIKey == "" {
		if r.Withheld != "" {
			return fmt.Errorf("profile %q points at %s, which is not where $%s belongs, so that key was not sent there. Name the variable this address takes in the profile's api_key_env, or set TALARIA_API_KEY", r.Name, r.BaseURL, r.Withheld)
		}
		return fmt.Errorf("profile %q needs an API key: set $%s (or TALARIA_API_KEY)", r.Name, r.KeyEnv)
	}
	return nil
}

// checkCloud reports what a cloud profile still lacks, in the words of that cloud.
func (r Resolved) checkCloud() error {
	if r.Withheld != "" {
		return fmt.Errorf("profile %q points at %s, which is not one of %s's own addresses, so $%s was not sent there. Name the variable this address takes in the profile's api_key_env, or set TALARIA_API_KEY", r.Name, r.BaseURL, r.Type, r.Withheld)
	}
	switch r.Type {
	case provider.TypeAzure:
		switch {
		case r.BaseURL == "":
			return fmt.Errorf("profile %q needs base_url: the address of your Azure OpenAI resource, like https://my-resource.openai.azure.com (or set AZURE_OPENAI_ENDPOINT)", r.Name)
		case r.APIKey == "":
			return fmt.Errorf("profile %q needs an API key: set $%s (or TALARIA_API_KEY). The model is the name of a deployment", r.Name, r.KeyEnv)
		}
	case provider.TypeVertex:
		switch {
		case r.Project == "":
			return fmt.Errorf("profile %q needs a project: set project in the profile, or GOOGLE_CLOUD_PROJECT", r.Name)
		case r.Region == "":
			return fmt.Errorf("profile %q needs a region such as us-central1 (or global): set region in the profile, or GOOGLE_CLOUD_LOCATION", r.Name)
		case r.APIKey == "":
			return fmt.Errorf("profile %q needs Google credentials: set $%s to the path of a service-account key file (or of the file `gcloud auth application-default login` writes)", r.Name, r.KeyEnv)
		}
	case provider.TypeBedrock:
		switch {
		case r.Region == "":
			return fmt.Errorf("profile %q needs a region such as us-east-1: set region in the profile, or AWS_REGION", r.Name)
		case r.APIKey == "" && (r.AccessKey == "" || r.SecretKey == ""):
			return fmt.Errorf("profile %q needs a sign-in: set $%s to a Bedrock API key, or AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY", r.Name, r.KeyEnv)
		}
	}
	return nil
}

// Spec converts to what provider.New takes.
func (r Resolved) Spec() provider.Spec {
	return provider.Spec{Type: r.Type, BaseURL: r.BaseURL, APIKey: r.APIKey, MaxTokens: r.MaxTokens, NoVision: r.NoVision,
		Thinking: r.Thinking, ReasoningEffort: r.ReasoningEffort,
		APIVersion: r.APIVersion, Project: r.Project, Region: r.Region,
		AccessKey: r.AccessKey, SecretKey: r.SecretKey, SessionToken: r.SessionToken}
}

// museEfforts are the reasoning levels Meta Model API takes. It has no "none": the Muse models always reason.
var museEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// validateThinking checks the settings only reasoning providers have: DeepSeek's thinking switch and effort,
// and Muse's effort.
func (p Profile) validateThinking(name, typ string) error {
	if typ == provider.TypeMuse {
		switch {
		case p.Thinking != nil:
			return fmt.Errorf("profile %q: the Muse models always reason, so there is no thinking setting to turn on or off: set reasoning_effort instead", name)
		case p.ReasoningEffort == "" || slices.Contains(museEfforts, p.ReasoningEffort):
			return nil
		}
		return fmt.Errorf("profile %q: reasoning_effort must be one of %s, not %q", name, strings.Join(museEfforts, ", "), p.ReasoningEffort)
	}
	if typ != provider.TypeDeepSeek {
		if p.Thinking != nil || p.ReasoningEffort != "" {
			return fmt.Errorf("profile %q: thinking and reasoning_effort only apply to types %q and %q", name, provider.TypeDeepSeek, provider.TypeMuse)
		}
		return nil
	}
	switch p.ReasoningEffort {
	case "", "low", "high", "max":
		return nil
	}
	return fmt.Errorf("profile %q: reasoning_effort must be low, high or max, not %q", name, p.ReasoningEffort)
}

func isLoopbackHost(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// sameHost reports whether two addresses are on the same host.
func sameHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Hostname() != "" && strings.EqualFold(ua.Hostname(), ub.Hostname())
}

func (c *Config) profileNames() string {
	if len(c.Profiles) == 0 {
		return "none defined"
	}
	return strings.Join(c.ProfileNames(), ", ")
}

// ProfileNames lists the configured profiles, sorted.
// profileFallbacks is every fallback named inside a profile.
func (c *Config) profileFallbacks() []string {
	var out []string
	for _, p := range c.Profiles {
		out = append(out, p.Fallbacks...)
	}
	return out
}

// FallbackChain is the profiles to try, in order, after the named one is not working: its own fallbacks if it
// has any, else the shared ones. The profile itself, repeats and names that are not defined are left out.
func (c *Config) FallbackChain(primary string) []string {
	names := c.Profiles[primary].Fallbacks
	if len(names) == 0 {
		names = c.FallbackProfiles
		if f := strings.TrimSpace(c.FallbackProfile); f != "" {
			names = append([]string{f}, names...)
		}
	}
	var out []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if _, ok := c.Profiles[n]; ok && n != primary && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// AutoFallbacks is what is tried after the named profile when nobody named any fallbacks: every other profile, the
// default one first and then the rest by name. It is empty when this is switched off.
func (c *Config) AutoFallbacks(primary string) []string {
	if c.NoAutoFallback {
		return nil
	}
	var out []string
	if d := c.DefaultProfile; d != primary {
		if _, ok := c.Profiles[d]; ok {
			out = append(out, d)
		}
	}
	var phones []string // the phone's model is slow and has no tools: it is the last one tried, never ahead of a real service
	for _, n := range c.ProfileNames() {
		if n != primary && !slices.Contains(out, n) {
			if c.Profiles[n].Type == provider.TypePhone {
				phones = append(phones, n)
				continue
			}
			out = append(out, n)
		}
	}
	return append(out, phones...)
}

func (c *Config) ProfileNames() []string {
	names := make([]string, 0, len(c.Profiles))
	for n := range c.Profiles {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// TelegramToken returns the bot token: telegram.token when set, else
// TALARIA_TELEGRAM_TOKEN, else the variable named by telegram.token_env.
func (c *Config) TelegramToken(getenv func(string) string) string {
	return c.Telegram.token(getenv, "TALARIA_TELEGRAM_TOKEN")
}

// DiscordToken returns the bot token: discord.token when set, else
// TALARIA_DISCORD_TOKEN, else the variable named by discord.token_env.
func (c *Config) DiscordToken(getenv func(string) string) string {
	return c.Discord.token(getenv, "TALARIA_DISCORD_TOKEN")
}

// SlackToken returns the bot token (xoxb-): slack.token when set, else TALARIA_SLACK_TOKEN, else the variable named by
// slack.token_env.
func (c *Config) SlackToken(getenv func(string) string) string {
	return secretFrom(c.Slack.Token, c.Slack.TokenEnv, getenv, "TALARIA_SLACK_TOKEN")
}

// SlackAppToken returns the app-level token (xapp-) Socket Mode connects with.
func (c *Config) SlackAppToken(getenv func(string) string) string {
	return secretFrom(c.Slack.AppToken, c.Slack.AppTokenEnv, getenv, "TALARIA_SLACK_APP_TOKEN")
}

// TeamsApp returns the Teams bot's app ID, client secret and tenant.
func (c *Config) TeamsApp(getenv func(string) string) (id, password, tenant string) {
	id = c.Teams.AppID
	if id == "" {
		id = getenv("TALARIA_TEAMS_APP_ID")
	}
	tenant = c.Teams.TenantID
	if tenant == "" {
		tenant = getenv("TALARIA_TEAMS_TENANT_ID")
	}
	return strings.TrimSpace(id), secretFrom(c.Teams.Password, c.Teams.PasswordEnv, getenv, "TALARIA_TEAMS_APP_PASSWORD"), strings.TrimSpace(tenant)
}

// WhatsAppToken returns the Cloud API access token.
func (c *Config) WhatsAppToken(getenv func(string) string) string {
	return secretFrom(c.WhatsApp.Token, c.WhatsApp.TokenEnv, getenv, "TALARIA_WHATSAPP_TOKEN")
}

// WhatsAppPhoneID returns the ID of the business phone number messages are sent from.
func (c *Config) WhatsAppPhoneID(getenv func(string) string) string {
	return strings.TrimSpace(secretFrom(c.WhatsApp.PhoneID, "", getenv, "TALARIA_WHATSAPP_PHONE_ID"))
}

// WhatsAppAppSecret returns the app secret that Meta signs each call to the webhook with.
func (c *Config) WhatsAppAppSecret(getenv func(string) string) string {
	return secretFrom(c.WhatsApp.AppSecret, c.WhatsApp.AppSecretEnv, getenv, "TALARIA_WHATSAPP_APP_SECRET")
}

// WhatsAppVerifyToken returns the string Meta sends back when it checks the webhook's address.
func (c *Config) WhatsAppVerifyToken(getenv func(string) string) string {
	return secretFrom(c.WhatsApp.VerifyToken, c.WhatsApp.VerifyTokenEnv, getenv, "TALARIA_WHATSAPP_VERIFY_TOKEN")
}

// EmailAuth says how the mailbox signs in: "" for an app password, else "google" or "microsoft" (OAuth).
func (c *Config) EmailAuth(getenv func(string) string) string {
	return strings.ToLower(strings.TrimSpace(secretFrom(c.Email.Auth, "", getenv, "TALARIA_EMAIL_AUTH")))
}

// EmailClientID is the OAuth client Talaria signs in to the mailbox as. It identifies the app, and is not secret.
func (c *Config) EmailClientID(getenv func(string) string) string {
	return strings.TrimSpace(secretFrom(c.Email.ClientID, "", getenv, "TALARIA_EMAIL_CLIENT_ID"))
}

// EmailClientSecret is that client's secret, for providers whose clients have one (Google's).
func (c *Config) EmailClientSecret(getenv func(string) string) string {
	return strings.TrimSpace(secretFrom(c.Email.ClientSecret, c.Email.ClientSecretEnv, getenv, "TALARIA_EMAIL_CLIENT_SECRET"))
}

// EmailTenant is the Microsoft tenant the sign-in goes through; empty means "common".
func (c *Config) EmailTenant(getenv func(string) string) string {
	return strings.TrimSpace(secretFrom(c.Email.Tenant, "", getenv, "TALARIA_EMAIL_TENANT"))
}

// XToken returns the X access token: x.token when set, else TALARIA_X_TOKEN,
// else the variable named by x.token_env.
func (c *Config) XToken(getenv func(string) string) string {
	return c.X.token(getenv, "TALARIA_X_TOKEN")
}

// First returns the first non-empty value: precedence in one line.
func First(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Example is what `tal config init` writes.
const Example = `{
  "default_profile": "openai",
  "profiles": {
    "openai": {
      "type": "openai",
      "api_key_env": "OPENAI_API_KEY",
      "model": "gpt-4o-mini"
    },
    "claude": {
      "type": "anthropic",
      "api_key_env": "ANTHROPIC_API_KEY",
      "model": "claude-sonnet-5-5"
    },
    "deepseek": {
      "type": "deepseek",
      "api_key_env": "DEEPSEEK_API_KEY",
      "model": "deepseek-flash"
    },
    "muse": {
      "type": "muse",
      "api_key_env": "MODEL_API_KEY",
      "model": "muse-spark-1.3"
    },
    "local": {
      "type": "openai",
      "base_url": "http://localhost:11434/v1",
      "model": "llama3.1"
    }
  },
  "telegram": {
    "token_env": "TALARIA_TELEGRAM_TOKEN",
    "allowed_users": [],
    "stream": true
  },
  "discord": {
    "token_env": "TALARIA_DISCORD_TOKEN",
    "allowed_users": [],
    "stream": true
  },
  "slack": {
    "token_env": "TALARIA_SLACK_TOKEN",
    "app_token_env": "TALARIA_SLACK_APP_TOKEN",
    "allowed_users": [],
    "stream": true
  },
  "whatsapp": {
    "token_env": "TALARIA_WHATSAPP_TOKEN",
    "app_secret_env": "TALARIA_WHATSAPP_APP_SECRET",
    "verify_token_env": "TALARIA_WHATSAPP_VERIFY_TOKEN",
    "allowed_users": []
  },
  "x": {
    "token_env": "TALARIA_X_TOKEN"
  },
  "mcp_servers": {}
}
`

// Init writes the example config, refusing to overwrite an existing file.
func Init(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s already exists", path)
		}
		return err
	}
	defer f.Close()
	_, err = f.WriteString(Example)
	return err
}

// RoutineProfileName is the profile scheduled prompts run on when they name none: the one chosen in routine_profile,
// else the first profile marked cheap, else "" (the chat's own). A name that is not a profile is ignored.
func (c *Config) RoutineProfileName() string {
	switch name := strings.TrimSpace(c.RoutineProfile); name {
	case "default":
		return ""
	case "":
		for _, n := range c.ProfileNames() {
			if slices.Contains(c.Profiles[n].BestFor, "cheap") {
				return n
			}
		}
		return ""
	default:
		if _, ok := c.Profiles[name]; ok {
			return name
		}
		return ""
	}
}

// Transcription says where voice notes are turned into text. Unset, the microphone button uses the browser's own
// dictation where it has one and is hidden where it does not.
type Transcription struct {
	// Provider is "openai" (any OpenAI-style /audio/transcriptions endpoint: OpenAI, Groq, a local Whisper server)
	// or "muse" (Meta's Muse Voice Transcribe). Empty with a key or address set means "openai".
	Provider  string `json:"provider,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	Model     string `json:"model,omitempty"`
	APIKey    string `json:"api_key,omitempty"`     // prefer api_key_env: keep secrets out of files
	APIKeyEnv string `json:"api_key_env,omitempty"` // the variable holding the key
	// Language biases recognition: a code such as "en" (openai) or a name such as "English" (muse). Empty detects it.
	Language string `json:"language,omitempty"`
	// Vocabulary lists names and terms to listen for, separated by commas.
	Vocabulary string `json:"vocabulary,omitempty"`
	// AutoSend sends a voice note as soon as it is turned into text, instead of putting the words in the message box to check first.
	AutoSend bool `json:"auto_send,omitempty"`
	// MaxSeconds is the longest voice note, 10 to 300; 120 when unset.
	MaxSeconds int `json:"max_seconds,omitempty"`
}

// Configured says whether a speech service has been chosen: an address, a key or a provider was set.
func (t Transcription) Configured() bool {
	return t.Provider != "" || t.BaseURL != "" || t.APIKey != "" || t.APIKeyEnv != ""
}

// Resolved fills in what was left out: the provider's usual address, model and key variable.
func (t Transcription) Resolved(getenv func(string) string) (provider, baseURL, model, key string, maxSeconds int) {
	provider = t.Provider
	if provider != "muse" {
		provider = "openai"
	}
	baseURL, model = t.BaseURL, t.Model
	defBase, defModel, defEnv := speech.Defaults(provider)
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defBase
	}
	if strings.TrimSpace(model) == "" {
		model = defModel
	}
	key = strings.TrimSpace(t.APIKey)
	if key == "" && getenv != nil {
		env := strings.TrimSpace(t.APIKeyEnv)
		if env == "" {
			env = defEnv
		}
		key = strings.TrimSpace(getenv(env))
	}
	maxSeconds = t.MaxSeconds
	if maxSeconds <= 0 {
		maxSeconds = speech.DefaultMaxSeconds
	}
	return provider, strings.TrimRight(strings.TrimSpace(baseURL), "/"), strings.TrimSpace(model), key, min(max(maxSeconds, 10), speech.MaxSecondsCap)
}

// Service builds the speech client from the settings, or says there is none: no service has been chosen, or one that
// needs a key has none (a local server on this machine may not).
func (t Transcription) Service(getenv func(string) string) (*speech.Service, bool) {
	if !t.Configured() {
		return nil, false
	}
	provider, baseURL, model, key, _ := t.Resolved(getenv)
	if key == "" && !localAddress(baseURL) {
		return nil, false
	}
	return &speech.Service{Provider: provider, BaseURL: baseURL, Model: model, Key: key, Language: strings.TrimSpace(t.Language), Vocabulary: strings.TrimSpace(t.Vocabulary)}, true
}

// Synthesis says where replies are turned into speech: any server with an OpenAI-style /audio/speech.
type Synthesis struct {
	BaseURL   string `json:"base_url,omitempty"`
	Model     string `json:"model,omitempty"`
	Voice     string `json:"voice,omitempty"`
	APIKey    string `json:"api_key,omitempty"`     // prefer api_key_env: keep secrets out of files
	APIKeyEnv string `json:"api_key_env,omitempty"` // the variable holding the key
}

// Configured says whether a speech service has been chosen: an address, a key or a variable was set.
func (t Synthesis) Configured() bool {
	return t.BaseURL != "" || t.APIKey != "" || t.APIKeyEnv != ""
}

// Resolved fills in what was left out: the usual address, model, voice and key variable.
func (t Synthesis) Resolved(getenv func(string) string) (baseURL, model, voice, key string) {
	defBase, defModel, defVoice, defEnv := speech.SpeakDefaults()
	baseURL, model, voice = strings.TrimSpace(t.BaseURL), strings.TrimSpace(t.Model), strings.TrimSpace(t.Voice)
	if baseURL == "" {
		baseURL = defBase
	}
	if model == "" {
		model = defModel
	}
	if voice == "" {
		voice = defVoice
	}
	key = strings.TrimSpace(t.APIKey)
	if key == "" && getenv != nil {
		env := strings.TrimSpace(t.APIKeyEnv)
		if env == "" && baseURL == defBase {
			env = defEnv
		}
		if env != "" {
			key = strings.TrimSpace(getenv(env))
		}
	}
	return
}

// Speaker builds the client from the settings, or says there is none: no service has been chosen, or one that needs a
// key has none (a server on this machine may not).
func (t Synthesis) Speaker(getenv func(string) string) (*speech.Speaker, bool) {
	if !t.Configured() {
		return nil, false
	}
	baseURL, model, voice, key := t.Resolved(getenv)
	if key == "" && !localAddress(baseURL) {
		return nil, false
	}
	return &speech.Speaker{BaseURL: baseURL, Model: model, Voice: voice, Key: key}, true
}

// localAddress says an address is on this machine, where a speech server may run with no key.
func localAddress(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}
