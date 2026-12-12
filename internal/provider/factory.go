package provider

import "fmt"

// Provider types accepted by New.
const (
	TypeOpenAI    = "openai"    // any OpenAI-compatible /chat/completions API
	TypeAnthropic = "anthropic" // the native Anthropic Messages API
	TypeDeepSeek  = "deepseek"  // DeepSeek's API: OpenAI-compatible, plus its reasoning_content and thinking settings
	TypeMuse      = "muse"      // Meta Model API (the Muse models): OpenAI-compatible, plus a reasoning effort
	TypeAzure     = "azure"     // an Azure OpenAI resource: deployments, an api-key header and an API version
	TypeVertex    = "vertex"    // Google Vertex AI, through its OpenAI-compatible endpoint (Gemini and the models Google hosts)
	TypeBedrock   = "bedrock"   // Amazon Bedrock, through the Converse API (Claude, Llama, Mistral, Nova and others)
)

// Types lists the provider types, in the order they are named to the user.
var Types = []string{TypeOpenAI, TypeAnthropic, TypeDeepSeek, TypeMuse, TypeAzure, TypeVertex, TypeBedrock, TypePhone}

// Known says whether typ is a provider type ("" counts: it means openai).
func Known(typ string) bool {
	for _, t := range Types {
		if t == typ {
			return typ != ""
		}
	}
	return typ == ""
}

// Cloud says whether a provider type belongs to a cloud account (Azure, Google, AWS) rather than a service with
// one address and one key: its address comes from a resource, project or region, and some of it has no default.
func Cloud(typ string) bool { return typ == TypeAzure || typ == TypeVertex || typ == TypeBedrock }

// TypesText names the provider types in a sentence: "openai", "anthropic", "deepseek", "muse" and so on.
func TypesText() string {
	out := ""
	for i, t := range Types {
		switch {
		case i == 0:
		case i == len(Types)-1:
			out += " or "
		default:
			out += ", "
		}
		out += fmt.Sprintf("%q", t)
	}
	return out
}

// Reasons says whether a provider type's models think before they answer, with an effort that can be set.
func Reasons(typ string) bool { return typ == TypeDeepSeek || typ == TypeMuse }

// Spec says how to reach a model API.
type Spec struct {
	Type      string // TypeOpenAI (default) or TypeAnthropic
	BaseURL   string // default depends on Type
	APIKey    string
	MaxTokens int // Anthropic only: per-reply limit
	// NoVision says the model cannot see images. They are then left out of what
	// is sent, with a note in their place, instead of the API refusing the request.
	NoVision bool
	// Thinking is DeepSeek's setting: "" (the service's default, on), "enabled" or "disabled".
	// ReasoningEffort is "" (the service's default) or a level the service knows: "low", "high" or
	// "max" for DeepSeek; "minimal", "low", "medium", "high", "xhigh" or "max" for Muse.
	Thinking        string
	ReasoningEffort string

	// The cloud types (Azure, Vertex, Bedrock) need to know which account's endpoint to use.
	// APIVersion is Azure's; Project and Region are Vertex's (Region "global" is allowed); Region is Bedrock's.
	APIVersion string
	Project    string
	Region     string
	// AccessKey, SecretKey and SessionToken are an AWS signing identity, which Bedrock uses when APIKey (a Bedrock
	// API key) is empty. For Vertex, APIKey is not a key at all but the Google credentials: the path of a
	// service-account key file or `gcloud` application-default credentials file, or that file's JSON itself.
	AccessKey, SecretKey, SessionToken string
}

// CloudBaseURL is the address a cloud provider type derives from its account details, "" when it cannot yet.
func CloudBaseURL(typ, region, project string) string {
	switch typ {
	case TypeBedrock:
		return BedrockBaseURL(region)
	case TypeVertex:
		if region == "" || project == "" {
			return ""
		}
		host := region + "-aiplatform.googleapis.com"
		if region == "global" {
			host = "aiplatform.googleapis.com"
		}
		return "https://" + host + "/v1/projects/" + project + "/locations/" + region + "/endpoints/openapi"
	}
	return ""
}

// DefaultBaseURL is the hosted endpoint for a provider type.
func DefaultBaseURL(typ string) string {
	switch typ {
	case TypeAnthropic:
		return "https://api.anthropic.com"
	case TypeDeepSeek:
		return "https://api.deepseek.com"
	case TypeMuse:
		return "https://api.meta.ai/v1"
	case TypePhone:
		return "" // it is reached over the phone link, not an address
	case TypeAzure, TypeVertex, TypeBedrock:
		return "" // it depends on the account: see CloudBaseURL
	}
	return "https://api.openai.com/v1"
}

func New(s Spec) (Provider, error) {
	base := s.BaseURL
	if base == "" {
		base = DefaultBaseURL(s.Type)
	}
	if base == "" {
		base = CloudBaseURL(s.Type, s.Region, s.Project)
	}
	switch s.Type {
	case TypePhone:
		return &Phone{MaxTokens: s.MaxTokens}, nil
	case TypeAzure:
		if base == "" {
			return nil, fmt.Errorf("an Azure profile needs base_url: the address of your resource, like https://my-resource.openai.azure.com")
		}
		o := NewOpenAI(base, s.APIKey)
		o.NoVision = s.NoVision
		o.Azure, o.APIVersion = true, s.APIVersion
		return o, nil
	case TypeVertex:
		if base == "" {
			return nil, fmt.Errorf("a Vertex profile needs a project and a region (a region such as us-central1, or global)")
		}
		g, err := newGoogleTokens(s.APIKey)
		if err != nil {
			return nil, err
		}
		o := NewOpenAI(base, "")
		o.NoVision = s.NoVision
		o.Token = g.Token
		return o, nil
	case TypeBedrock:
		s.BaseURL = base
		return NewBedrock(s)
	case "", TypeOpenAI:
		o := NewOpenAI(base, s.APIKey)
		o.NoVision = s.NoVision
		return o, nil
	case TypeDeepSeek:
		o := NewOpenAI(base, s.APIKey)
		o.NoVision = s.NoVision
		o.PassReasoning = true
		o.Thinking, o.ReasoningEffort = s.Thinking, s.ReasoningEffort
		return o, nil
	case TypeMuse:
		// Chat Completions on Meta Model API is the OpenAI shape. The Muse models always reason, and keep that
		// reasoning to themselves: there is nothing to send back, only how hard to think.
		o := NewOpenAI(base, s.APIKey)
		o.NoVision = s.NoVision
		o.ReasoningEffort = s.ReasoningEffort
		return o, nil
	case TypeAnthropic:
		a := NewAnthropic(base, s.APIKey, s.MaxTokens)
		a.NoVision = s.NoVision
		return a, nil
	}
	return nil, fmt.Errorf("unknown provider type %q (use %s)", s.Type, TypesText())
}
