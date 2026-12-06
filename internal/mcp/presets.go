package mcp

// Preset is a hosted service Talaria knows the MCP address of, so `tal connect NAME` can set it up without anyone
// writing the config entry by hand. It is only a starting entry: once it is in the config file it is the person's to edit.
type Preset struct {
	Name  string // the server's name in the config, and what is typed after `tal connect`
	Label string // what a person calls it
	URL   string
	// Note is said after signing in: what runs on its own, and what to change for something stricter.
	Note string
}

// Presets are the services `tal connect` can set up by name, in the order they are listed. Each signs in with OAuth and
// registers Talaria itself, so there is nothing to create on the service's side.
func Presets() []Preset {
	if presetsOverride != nil {
		return presetsOverride
	}
	return []Preset{
		{
			Name: "notion", Label: "Notion", URL: "https://mcp.notion.com/mcp",
			Note: "Notion's own tools work with what you can see in the workspace you chose; guests cannot connect. Searching and reading run on their own, and anything that creates or changes a page asks first.",
		},
		{
			Name: "linear", Label: "Linear", URL: "https://mcp.linear.app/mcp",
			Note: "Finding and reading issues run on their own, and anything that creates or changes one asks first. For a sign-in that cannot write at all, set this server's url to https://mcp.linear.app/mcp/readonly.",
		},
	}
}

var presetsOverride []Preset

// SetPresets replaces the built-in services until the returned function is called. It is for tests, which cannot
// reach the real services.
func SetPresets(ps []Preset) (restore func()) {
	old := presetsOverride
	presetsOverride = ps
	return func() { presetsOverride = old }
}

// PresetFor finds a preset by the name typed after `tal connect`.
func PresetFor(name string) (Preset, bool) {
	for _, p := range Presets() {
		if p.Name == name {
			return p, true
		}
	}
	return Preset{}, false
}

// Server is the config entry for the preset: an OAuth sign-in, with only what reads allowed to run unasked. Everything
// that sends, posts or deletes still asks (see Permissions).
func (p Preset) Server() Server {
	return Server{URL: p.URL, OAuth: &OAuthConfig{}, Permissions: PermReads}
}
