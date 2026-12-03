package main

import (
	"strings"
	"testing"

	"talaria/internal/config"
	"talaria/internal/gateway/slack"
)

func TestPhoneAllowlistTakesNumbersAsPeopleWriteThem(t *testing.T) {
	get := func(v string) func(string) string {
		return func(k string) string {
			if k == "TALARIA_WHATSAPP_ALLOWED_USERS" {
				return v
			}
			return ""
		}
	}
	got, err := phoneAllowlist(get("+234 801 234 5678, 14155550123,"), "TALARIA_WHATSAPP_ALLOWED_USERS", nil)
	if err != nil || len(got) != 2 || !got[2348012345678] || !got[14155550123] {
		t.Errorf("%v %v", got, err)
	}
	if _, err := phoneAllowlist(get("abc"), "TALARIA_WHATSAPP_ALLOWED_USERS", nil); err == nil || !strings.Contains(err.Error(), "TALARIA_WHATSAPP_ALLOWED_USERS") {
		t.Errorf("a bad number: %v", err)
	}
	// The variable wins over the file, as for the other services.
	got, _ = phoneAllowlist(get("111"), "TALARIA_WHATSAPP_ALLOWED_USERS", config.Phones{222})
	if len(got) != 1 || !got[111] {
		t.Errorf("%v", got)
	}
	got, _ = phoneAllowlist(get(""), "TALARIA_WHATSAPP_ALLOWED_USERS", config.Phones{222})
	if len(got) != 1 || !got[222] {
		t.Errorf("%v", got)
	}
}

func TestSlackAllowlistReadsMemberIDs(t *testing.T) {
	none := func(string) string { return "" }
	got, err := slackAllowlist(none, []string{"U01ABCDEF2G"})
	n, _ := slack.UserNumber("U01ABCDEF2G")
	if err != nil || len(got) != 1 || !got[n] {
		t.Errorf("%v %v", got, err)
	}
	if _, err := slackAllowlist(none, []string{"alice"}); err == nil || !strings.Contains(err.Error(), "slack.allowed_users") {
		t.Errorf("a name is not a member ID: %v", err)
	}
	env := func(k string) string {
		if k == "TALARIA_SLACK_ALLOWED_USERS" {
			return "W01ABCDEF2G"
		}
		return ""
	}
	if got, err := slackAllowlist(env, []string{"U01ABCDEF2G"}); err != nil || len(got) != 1 || got[n] {
		t.Errorf("the variable should win: %v %v", got, err)
	}
	if _, err := slackAllowlist(func(k string) string {
		if k == "TALARIA_SLACK_ALLOWED_USERS" {
			return "nope"
		}
		return ""
	}, nil); err == nil || !strings.Contains(err.Error(), "TALARIA_SLACK_ALLOWED_USERS") {
		t.Errorf("a bad variable: %v", err)
	}
}

func TestWhatsAppSaysWhatItStillNeeds(t *testing.T) {
	cfg := &config.Config{}
	none := func(string) string { return "" }
	missing := strings.Join(whatsAppMissing(cfg, none, false), "|")
	for _, want := range []string{"PHONE_ID", "APP_SECRET", "VERIFY_TOKEN", "web app"} {
		if !strings.Contains(missing, want) {
			t.Errorf("%q is not asked for: %s", want, missing)
		}
	}
	all := func(k string) string {
		return map[string]string{"TALARIA_WHATSAPP_PHONE_ID": "1", "TALARIA_WHATSAPP_APP_SECRET": "s", "TALARIA_WHATSAPP_VERIFY_TOKEN": "v"}[k]
	}
	if m := whatsAppMissing(cfg, all, true); len(m) != 0 {
		t.Errorf("everything is set but %v", m)
	}
	if m := whatsAppMissing(cfg, all, false); len(m) != 1 || !strings.Contains(m[0], "web app") {
		t.Errorf("the web app is needed to receive: %v", m)
	}
}
