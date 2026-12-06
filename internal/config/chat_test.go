package config

import (
	"encoding/json"
	"testing"
)

func TestPhonesReadTheWaysPeopleTypeThem(t *testing.T) {
	var w WhatsApp
	if err := json.Unmarshal([]byte(`{"allowed_users":["+234 801 234 5678", 14155550123, "(415) 555-0199"]}`), &w); err != nil {
		t.Fatal(err)
	}
	want := Phones{2348012345678, 14155550123, 4155550199}
	if len(w.AllowedUsers) != 3 || w.AllowedUsers[0] != want[0] || w.AllowedUsers[1] != want[1] || w.AllowedUsers[2] != want[2] {
		t.Errorf("%v", w.AllowedUsers)
	}
	out, _ := json.Marshal(w)
	if string(out) != `{"allowed_users":["2348012345678","14155550123","4155550199"]}` {
		t.Errorf("written back as %s", out)
	}
	for _, bad := range []string{`["abc"]`, `["0"]`, `[""]`, `["-5"]`} {
		var p Phones
		if err := p.UnmarshalJSON([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestSlackAndWhatsAppSecretsComeFromTheFileThenTheEnvironment(t *testing.T) {
	env := map[string]string{
		"TALARIA_SLACK_TOKEN": "xoxb-env", "TALARIA_SLACK_APP_TOKEN": "xapp-env", "MY_APP": "xapp-named",
		"TALARIA_WHATSAPP_TOKEN": "wa-env", "TALARIA_WHATSAPP_PHONE_ID": " 123 ", "TALARIA_WHATSAPP_APP_SECRET": "sec-env", "TALARIA_WHATSAPP_VERIFY_TOKEN": "ver-env",
	}
	get := func(k string) string { return env[k] }
	c := &Config{}
	if c.SlackToken(get) != "xoxb-env" || c.SlackAppToken(get) != "xapp-env" || c.WhatsAppToken(get) != "wa-env" ||
		c.WhatsAppPhoneID(get) != "123" || c.WhatsAppAppSecret(get) != "sec-env" || c.WhatsAppVerifyToken(get) != "ver-env" {
		t.Error("the environment was not read")
	}
	c.Slack = Slack{Token: "xoxb-file", AppTokenEnv: "MY_APP"}
	c.WhatsApp = WhatsApp{PhoneID: "999", AppSecret: "sec-file"}
	if c.SlackToken(get) != "xoxb-file" || c.WhatsAppPhoneID(get) != "999" || c.WhatsAppAppSecret(get) != "sec-file" {
		t.Error("the file does not win")
	}
	if c.SlackAppToken(get) != "xapp-env" { // the variable Talaria always reads comes before the one the file names
		t.Errorf("app token %q", c.SlackAppToken(get))
	}
	if !c.hasInlineSecrets() {
		t.Error("a token written into the file is not noticed")
	}
	c = &Config{WhatsApp: WhatsApp{VerifyToken: "x"}}
	if !c.hasInlineSecrets() {
		t.Error("an inline verify token is not noticed")
	}
}

func TestMailOAuthSettingsAreReadFromTheFileThenTheEnvironment(t *testing.T) {
	env := map[string]string{"TALARIA_EMAIL_AUTH": " Google ", "TALARIA_EMAIL_CLIENT_ID": "env-id", "TALARIA_EMAIL_CLIENT_SECRET": "env-secret", "TALARIA_EMAIL_TENANT": "contoso.com", "NAMED": "named-secret"}
	get := func(k string) string { return env[k] }
	c := &Config{}
	if c.EmailAuth(get) != "google" || c.EmailClientID(get) != "env-id" || c.EmailClientSecret(get) != "env-secret" || c.EmailTenant(get) != "contoso.com" {
		t.Error("the environment was not read")
	}
	c.Email = Email{Auth: "microsoft", ClientID: "file-id", ClientSecretEnv: "NAMED"}
	if c.EmailAuth(get) != "microsoft" || c.EmailClientID(get) != "file-id" {
		t.Error("the file does not win")
	}
	if c.EmailClientSecret(get) != "env-secret" { // the variable Talaria always reads comes before the one the file names
		t.Errorf("secret %q", c.EmailClientSecret(get))
	}
	if (&Config{}).EmailAuth(func(string) string { return "" }) != "" {
		t.Error("an app password mailbox reports an OAuth provider")
	}
	if c.hasInlineSecrets() {
		t.Error("a client ID alone is not a secret")
	}
	c.Email.ClientSecret = "inline"
	if !c.hasInlineSecrets() {
		t.Error("an inline client secret is not noticed")
	}
	var back Email
	if err := json.Unmarshal([]byte(`{"auth":"google","client_id":"i","client_secret_env":"X","tenant":"t"}`), &back); err != nil || back.Auth != "google" || back.ClientSecretEnv != "X" || back.Tenant != "t" {
		t.Errorf("%+v %v", back, err)
	}
}
