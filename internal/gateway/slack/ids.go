// Package slack is a Slack gateway: a Socket Mode connection for events and button presses (so it needs no public
// address, and works from a laptop), the Web API for sending, an allowlist, and button approvals for risky tools. It
// serves direct messages only, as the Discord gateway does.
package slack

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The chat engine identifies a person and a message by an int64. Slack writes them as strings, and both fit a number
// without any table to remember:
//
//   - a user ID is 9 to 12 capital letters and digits, which read as a base-36 number, one that fits an int64 as long as it
//     starts with the U or W Slack gives users (U01ABC2DEF is a number, and the number is U01ABC2DEF again);
//   - a message's ts is seconds and six decimals ("1700000000.123456"), which are microseconds as a whole number.

var (
	userRe = regexp.MustCompile(`^[UW][A-Z0-9]{8,11}$`)
	tsRe   = regexp.MustCompile(`^(\d{1,12})\.(\d{6})$`)
)

// UserNumber turns a Slack user ID into the engine's number for them.
func UserNumber(id string) (int64, bool) {
	if !userRe.MatchString(id) {
		return 0, false
	}
	n, err := strconv.ParseInt(id, 36, 64)
	return n, err == nil && n > 0
}

// UserID turns the engine's number back into a Slack user ID.
func UserID(n int64) string { return strings.ToUpper(strconv.FormatInt(n, 36)) }

// tsNumber turns a message's ts into the engine's number for it.
func tsNumber(ts string) (int64, error) {
	m := tsRe.FindStringSubmatch(ts)
	if m == nil {
		return 0, fmt.Errorf("Slack gave a message time it does not understand: %q", ts)
	}
	sec, _ := strconv.ParseInt(m[1], 10, 64)
	micro, _ := strconv.ParseInt(m[2], 10, 64)
	return sec*1_000_000 + micro, nil
}

// tsString turns the engine's number back into a ts.
func tsString(n int64) string { return fmt.Sprintf("%d.%06d", n/1_000_000, n%1_000_000) }

// ParseUsers reads an allowlist: Slack user IDs separated by commas or spaces. A member ID is on the person's profile
// (More, Copy member ID), and the bot says it to anyone who writes !whoami.
func ParseUsers(text string) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if err := addUser(out, f); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UsersFrom builds an allowlist from a list of IDs, as the config file holds them.
func UsersFrom(ids []string) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, id := range ids {
		if err := addUser(out, strings.TrimSpace(id)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func addUser(set map[int64]bool, id string) error {
	n, ok := UserNumber(strings.ToUpper(id))
	if !ok {
		return fmt.Errorf("%q is not a Slack member ID (it looks like U01ABC2DEF)", id)
	}
	set[n] = true
	return nil
}
