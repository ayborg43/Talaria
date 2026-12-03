package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// A cloud profile saved from the settings form keeps its region, project and API version, shows them back, and an
// edit that leaves a field empty does not wipe it.
func TestACloudProfileIsSavedWithItsAccountDetails(t *testing.T) {
	r := fallbackRig(t)
	for name, body := range map[string]map[string]any{
		"aws":   {"name": "aws", "type": "bedrock", "region": "eu-west-1", "model": "us.anthropic.claude-sonnet-4-5-20250929-v1:0", "api_key_env": "AWS_BEARER_TOKEN_BEDROCK"},
		"gcp":   {"name": "gcp", "type": "vertex", "project": "p1", "region": "global", "model": "google/gemini-2.5-flash"},
		"azure": {"name": "azure", "type": "azure", "base_url": "https://r.openai.azure.com", "api_version": "2025-01-01-preview", "model": "dep"},
	} {
		if resp, b := r.do("POST", "/api/settings", body); resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, b)
		}
	}
	p := r.srv.Cfg.Profiles
	if a := p["aws"]; a.Type != "bedrock" || a.Region != "eu-west-1" || a.APIKeyEnv != "AWS_BEARER_TOKEN_BEDROCK" ||
		p["gcp"].Project != "p1" || p["gcp"].Region != "global" || p["azure"].APIVersion != "2025-01-01-preview" {
		t.Fatalf("saved: %+v", p)
	}

	// An edit that changes only the model keeps the rest.
	if resp, _ := r.do("POST", "/api/settings", map[string]any{"name": "gcp", "model": "google/gemini-2.5-pro"}); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if g := r.srv.Cfg.Profiles["gcp"]; g.Project != "p1" || g.Region != "global" || g.Model != "google/gemini-2.5-pro" {
		t.Errorf("edit: %+v", g)
	}

	// The settings page is told them, so the form shows what is set.
	_, b := r.do("GET", "/api/settings", nil)
	var view struct {
		Profiles []struct{ Name, Type, Region, Project string }
		Presets  []struct{ Label, Type, Region string }
	}
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, pr := range view.Profiles {
		found[pr.Name] = pr.Type + "/" + pr.Region + "/" + pr.Project
	}
	if found["aws"] != "bedrock/eu-west-1/" || found["gcp"] != "vertex/global/p1" {
		t.Errorf("shown: %v", found)
	}
	presets := map[string]string{}
	for _, pr := range view.Presets {
		presets[pr.Label] = pr.Type + "/" + pr.Region
	}
	if presets["Amazon Bedrock"] != "bedrock/us-east-1" || presets["Google Vertex AI"] != "vertex/us-central1" || presets["Azure OpenAI"] != "azure/" {
		t.Errorf("presets: %v", presets)
	}

	// An unknown type is still refused, naming the types there are.
	if resp, b := r.do("POST", "/api/settings", map[string]any{"name": "x", "type": "gemini"}); resp.StatusCode != 400 || !strings.Contains(string(b), "bedrock") {
		t.Errorf("unknown type: %d %s", resp.StatusCode, b)
	}
}
