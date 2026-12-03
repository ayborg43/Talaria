package config

import (
	"strings"
	"testing"

	"talaria/internal/provider"
)

func resolveOne(t *testing.T, p Profile, kv ...string) (Resolved, error) {
	t.Helper()
	c := &Config{Profiles: map[string]Profile{"x": p}}
	r, err := c.Resolve(Overrides{Profile: "x"}, env(kv...))
	if err != nil {
		return r, err
	}
	return r, r.CheckKey()
}

func TestBedrockProfile(t *testing.T) {
	// A Bedrock API key wins, and the region comes from the usual variable.
	r, err := resolveOne(t, Profile{Type: "bedrock"}, "AWS_BEARER_TOKEN_BEDROCK", "brk", "AWS_REGION", "eu-west-1")
	if err != nil || r.APIKey != "brk" || r.Region != "eu-west-1" || r.BaseURL != "https://bedrock-runtime.eu-west-1.amazonaws.com" {
		t.Fatalf("bearer: %+v %v", r, err)
	}
	if r.Model != "us.anthropic.claude-sonnet-4-5-20250929-v1:0" {
		t.Errorf("default model %q", r.Model)
	}
	// With no API key, an AWS access key is used, session token included.
	r, err = resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1"}, "AWS_ACCESS_KEY_ID", "AK", "AWS_SECRET_ACCESS_KEY", "SK", "AWS_SESSION_TOKEN", "ST")
	if err != nil || r.APIKey != "" || r.AccessKey != "AK" || r.SecretKey != "SK" || r.SessionToken != "ST" || r.KeySource != "$AWS_ACCESS_KEY_ID" {
		t.Fatalf("access key: %+v %v", r, err)
	}
	if s := r.Spec(); s.AccessKey != "AK" || s.Region != "us-east-1" || s.Type != "bedrock" {
		t.Errorf("spec %+v", s)
	}
	// The preset names the bearer variable; when it is unset the access key still works.
	if r, err = resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1", APIKeyEnv: "AWS_BEARER_TOKEN_BEDROCK"}, "AWS_ACCESS_KEY_ID", "AK", "AWS_SECRET_ACCESS_KEY", "SK"); err != nil || r.AccessKey != "AK" {
		t.Errorf("access key beside a named variable: %+v %v", r, err)
	}
	// What is missing is said in AWS's words.
	if _, err = resolveOne(t, Profile{Type: "bedrock"}, "AWS_BEARER_TOKEN_BEDROCK", "brk"); err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("no region: %v", err)
	}
	if _, err = resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1"}); err == nil || !strings.Contains(err.Error(), "AWS_ACCESS_KEY_ID") {
		t.Errorf("no sign-in: %v", err)
	}
	// Half an access key is no key.
	if _, err = resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1"}, "AWS_ACCESS_KEY_ID", "AK"); err == nil {
		t.Error("an access key id with no secret was accepted")
	}
}

// The usual AWS variables are sent only to AWS: a profile pointed anywhere else is not handed them.
func TestCloudCredentialsStayWithTheirCloud(t *testing.T) {
	aws := []string{"AWS_BEARER_TOKEN_BEDROCK", "brk", "AWS_ACCESS_KEY_ID", "AK", "AWS_SECRET_ACCESS_KEY", "SK"}
	r, err := resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1", BaseURL: "https://proxy.example.com"}, aws...)
	if err == nil || r.APIKey != "" || r.AccessKey != "" || r.Withheld == "" || !strings.Contains(err.Error(), "not one of bedrock's own addresses") {
		t.Fatalf("a foreign address got the keys: %+v %v", r, err)
	}
	// Naming the variable in the profile is the owner's say-so.
	if r, err = resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1", BaseURL: "https://proxy.example.com", APIKeyEnv: "AWS_BEARER_TOKEN_BEDROCK"}, aws...); err != nil || r.APIKey != "brk" {
		t.Errorf("named variable: %+v %v", r, err)
	}
	// A VPC endpoint is still AWS.
	if r, err = resolveOne(t, Profile{Type: "bedrock", Region: "us-east-1", BaseURL: "https://vpce-1.bedrock-runtime.us-east-1.vpce.amazonaws.com"}, aws...); err != nil || r.APIKey != "brk" {
		t.Errorf("amazonaws.com address: %+v %v", r, err)
	}
	if _, err = resolveOne(t, Profile{Type: "azure", BaseURL: "https://evil.example.com"}, "AZURE_OPENAI_API_KEY", "k"); err == nil {
		t.Error("an Azure key went to a foreign address")
	}
	if _, err = resolveOne(t, Profile{Type: "azure", BaseURL: "https://my-res.openai.azure.com"}, "AZURE_OPENAI_API_KEY", "k"); err != nil {
		t.Errorf("an Azure address: %v", err)
	}
	// An address that merely ends with the same letters is not that cloud's.
	if _, err = resolveOne(t, Profile{Type: "azure", BaseURL: "https://notazure.com"}, "AZURE_OPENAI_API_KEY", "k"); err == nil {
		t.Error("notazure.com was taken for Azure")
	}
}

func TestAzureAndVertexProfiles(t *testing.T) {
	r, err := resolveOne(t, Profile{Type: "azure"}, "AZURE_OPENAI_API_KEY", "k", "AZURE_OPENAI_ENDPOINT", "https://r.openai.azure.com", "AZURE_OPENAI_API_VERSION", "2025-01-01-preview")
	if err != nil || r.BaseURL != "https://r.openai.azure.com" || r.APIVersion != "2025-01-01-preview" || r.APIKey != "k" {
		t.Fatalf("azure from the environment: %+v %v", r, err)
	}
	if _, err = resolveOne(t, Profile{Type: "azure"}, "AZURE_OPENAI_API_KEY", "k"); err == nil || !strings.Contains(err.Error(), "base_url") {
		t.Errorf("azure with no address: %v", err)
	}
	if r, err = resolveOne(t, Profile{Type: "azure", BaseURL: "https://r.openai.azure.com", APIVersion: "v1"}, "AZURE_OPENAI_API_KEY", "k"); err != nil || r.APIVersion != "v1" || r.Spec().APIVersion != "v1" {
		t.Errorf("azure api version: %+v %v", r, err)
	}

	r, err = resolveOne(t, Profile{Type: "vertex", Project: "proj", Region: "global"}, "GOOGLE_APPLICATION_CREDENTIALS", "/keys/sa.json")
	if err != nil || r.APIKey != "/keys/sa.json" || r.BaseURL != "https://aiplatform.googleapis.com/v1/projects/proj/locations/global/endpoints/openapi" {
		t.Fatalf("vertex: %+v %v", r, err)
	}
	if r, err = resolveOne(t, Profile{Type: "vertex"}, "GOOGLE_APPLICATION_CREDENTIALS", "/k.json", "GOOGLE_CLOUD_PROJECT", "p", "GOOGLE_CLOUD_LOCATION", "us-central1"); err != nil || r.Project != "p" || r.Region != "us-central1" {
		t.Errorf("vertex from the environment: %+v %v", r, err)
	}
	for name, p := range map[string]Profile{"project": {Type: "vertex", Region: "us-central1"}, "region": {Type: "vertex", Project: "p"}} {
		if _, err = resolveOne(t, p, "GOOGLE_APPLICATION_CREDENTIALS", "/k.json"); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("vertex with no %s: %v", name, err)
		}
	}
	if _, err = resolveOne(t, Profile{Type: "vertex", Project: "p", Region: "us-central1"}); err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Errorf("vertex with no credentials: %v", err)
	}
}

func TestCloudTypesAreKnownEverywhere(t *testing.T) {
	for _, typ := range []string{"azure", "vertex", "bedrock"} {
		if _, err := (&Config{Profiles: map[string]Profile{"x": {Type: typ}}}).Resolve(Overrides{Profile: "x"}, env()); err != nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
	// The AWS secrets are named with the model keys, so the shell tool's environment drops them.
	have := map[string]bool{}
	for _, k := range DefaultKeyEnvs() {
		have[k] = true
	}
	for _, k := range []string{"AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_ACCESS_KEY_ID", "AWS_BEARER_TOKEN_BEDROCK", "AZURE_OPENAI_API_KEY"} {
		if !have[k] {
			t.Errorf("%s is not treated as a model key", k)
		}
	}
	// Every preset names a type the factory knows, and a cloud preset fills what that cloud needs.
	for _, pr := range Presets() {
		if !provider.Known(pr.Type) {
			t.Errorf("preset %s has unknown type %q", pr.Label, pr.Type)
		}
	}
	for _, pr := range Presets() {
		if pr.Type == "bedrock" && pr.Region == "" || pr.Type == "vertex" && pr.Region == "" || pr.Type == "azure" && pr.APIVersion == "" {
			t.Errorf("preset %s leaves out what its cloud needs", pr.Label)
		}
	}
}
