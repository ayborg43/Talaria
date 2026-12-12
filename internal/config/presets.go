package config

// Preset is a one-click starting point for a profile: fill-in values for the
// settings form, all still editable. Anything OpenAI-compatible connects
// through type "openai" with its own address.
type Preset struct {
	Label   string `json:"label"`
	Type    string `json:"type"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	KeyEnv  string `json:"key_env"`
	Hint    string `json:"hint"`
	// Region, Project and APIVersion are filled in for the cloud types, which need them.
	Region     string `json:"region,omitempty"`
	Project    string `json:"project,omitempty"`
	APIVersion string `json:"api_version,omitempty"`
	// NeedsKey is false when the endpoint answers without one (a local model).
	NeedsKey bool `json:"needs_key"`
}

// Presets are the providers the settings page offers. Models move fast: these
// are starting points, and the form keeps whatever the user types instead.
func Presets() []Preset {
	return []Preset{
		{Label: "OpenAI", Type: "openai", Model: "gpt-4o-mini", KeyEnv: "OPENAI_API_KEY", NeedsKey: true,
			Hint: "OpenAI's own API. Paste a key from platform.openai.com."},
		{Label: "Anthropic", Type: "anthropic", Model: "claude-sonnet-4-5", KeyEnv: "ANTHROPIC_API_KEY", NeedsKey: true,
			Hint: "Anthropic's own API. Paste a key from console.anthropic.com."},
		{Label: "DeepSeek", Type: "deepseek", Model: "deepseek-chat", KeyEnv: "DEEPSEEK_API_KEY", NeedsKey: true,
			Hint: "DeepSeek's own API, with its thinking settings. Paste a key from platform.deepseek.com."},
		{Label: "Meta Muse", Type: "muse", Model: "muse-spark-1.3", KeyEnv: "MODEL_API_KEY", NeedsKey: true,
			Hint: "Meta Model API. Paste a key from the API keys tab at dev.meta.ai (it starts with LLM_). Models: muse-spark-1.3, muse-wonder-1.0 for the hardest work, muse-ember-1.0 for cheap, fast jobs."},
		{Label: "Itera Compute", Type: "openai", BaseURL: "https://api.iteracompute.com/v1", Model: "qwen/qwen3.8-27b", KeyEnv: "ITERACOMPUTE_API_KEY", NeedsKey: true,
			Hint: "One key for many models (Qwen, Kimi, GLM, MiniMax, DeepSeek, and more), and a free one to start with. Paste a key from platform.iteracompute.com. Use the Models button to list what the key can use."},
		{Label: "NVIDIA", Type: "openai", BaseURL: "https://integrate.api.nvidia.com/v1", Model: "nvidia/nemotron-3-super-120b-a12b", KeyEnv: "NVIDIA_API_KEY", NeedsKey: true,
			Hint: "NVIDIA's hosted models (NIM): Nemotron, and others from Meta, Mistral and DeepSeek. Paste a key from build.nvidia.com (it starts with nvapi-). Use the Models button to list what the key can use."},
		{Label: "OpenRouter", Type: "openai", BaseURL: "https://openrouter.ai/api/v1", Model: "anthropic/claude-sonnet-4", KeyEnv: "OPENROUTER_API_KEY", NeedsKey: true,
			Hint: "One key for many models. Set the model to any id from openrouter.ai/models."},
		{Label: "Ollama", Type: "openai", BaseURL: "http://localhost:11434/v1", Model: "llama3.1",
			Hint: "Models on your own machine: no key, no account. Install Ollama and pull a model first."},
		{Label: "This phone", Type: "phone", Model: "on-phone",
			Hint: "The small model on your own phone (Talaria on Android, Settings, On-phone model). Free and private, but slow and with no tools: good for short summaries, drafts and quick answers, and as a last fallback. Works only while the phone is linked."},
		{Label: "Google Gemini", Type: "openai", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-2.0-flash", KeyEnv: "GEMINI_API_KEY", NeedsKey: true,
			Hint: "Google's models through their OpenAI-compatible endpoint. Paste a key from aistudio.google.com."},
		{Label: "Azure OpenAI", Type: "azure", Model: "gpt-4o-mini", KeyEnv: "AZURE_OPENAI_API_KEY", NeedsKey: true, APIVersion: "2024-10-21",
			Hint: "Your own Azure OpenAI resource. Base URL is the resource's address (https://my-resource.openai.azure.com), the key is from its Keys and Endpoint page, and the model is the name you gave the deployment."},
		{Label: "Google Vertex AI", Type: "vertex", Model: "google/gemini-2.5-flash", KeyEnv: "GOOGLE_APPLICATION_CREDENTIALS", NeedsKey: true, Region: "us-central1",
			Hint: "Gemini and the other models Google hosts, on your own Google Cloud project. Fill in the project and region. The key variable holds the path of a service-account key file (or of the file gcloud auth application-default login writes). Model names carry the publisher, like google/gemini-2.5-flash."},
		{Label: "Amazon Bedrock", Type: "bedrock", Model: "us.anthropic.claude-sonnet-4-5-20250929-v1:0", KeyEnv: "AWS_BEARER_TOKEN_BEDROCK", NeedsKey: false, Region: "us-east-1",
			Hint: "Claude, Llama, Mistral, Nova and more on your own AWS account. Fill in the region. Sign in with a Bedrock API key (paste it, or name its variable), or leave the key blank and set AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY where Talaria runs. Replies arrive whole, not word by word."},
		{Label: "Mistral", Type: "openai", BaseURL: "https://api.mistral.ai/v1", Model: "mistral-large-latest", KeyEnv: "MISTRAL_API_KEY", NeedsKey: true,
			Hint: "Mistral's own API. Paste a key from console.mistral.ai."},
		{Label: "xAI", Type: "openai", BaseURL: "https://api.x.ai/v1", Model: "grok-4", KeyEnv: "XAI_API_KEY", NeedsKey: true,
			Hint: "xAI's own API. Paste a key from console.x.ai."},
		{Label: "OpenAI-compatible", Type: "openai", NeedsKey: true,
			Hint: "Any other endpoint with an OpenAI-style /chat/completions API (a proxy, a local server, another cloud): paste its base URL, model and key below."},
	}
}
