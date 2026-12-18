package internal

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// LLM providers supported by `odin run`.
const (
	ProviderOllama     = "ollama"
	ProviderOpenRouter = "openrouter"
)

const (
	DefaultOllamaURL       = "http://localhost:11434"
	DefaultOllamaModel     = "qwen3:8b"
	OpenRouterURL          = "https://openrouter.ai/api/v1"
	DefaultOpenRouterModel = "openrouter/auto"
	// OpenRouterKeyName is the keys.json / environment entry holding the
	// OpenRouter API key.
	OpenRouterKeyName = "OPENROUTER_API_KEY"
)

// Config is the user configuration persisted at ~/.odin/config.json.
type Config struct {
	LLM *LLMConfig `json:"llm,omitempty"`
}

// LLMConfig selects the LLM injected into agents that declare `llm = true`.
// Provider is tried first; the other provider is used as a fallback when it
// is usable (Ollama reachable with the model pulled, or an OpenRouter key).
type LLMConfig struct {
	Provider   string           `json:"provider"`
	Ollama     OllamaConfig     `json:"ollama"`
	OpenRouter OpenRouterConfig `json:"openrouter"`
	// MaxTokens and MaxCost cap every run; 0 means no limit.
	MaxTokens int     `json:"max_tokens,omitempty"`
	MaxCost   float64 `json:"max_cost,omitempty"`
}

// Budget returns the limits applied to every run.
func (c *LLMConfig) Budget() Budget {
	if c == nil {
		return Budget{}
	}
	return Budget{MaxTokens: c.MaxTokens, MaxCost: c.MaxCost}
}

type OllamaConfig struct {
	URL   string `json:"url,omitempty"`
	Model string `json:"model,omitempty"`
}

type OpenRouterConfig struct {
	Model string `json:"model,omitempty"`
}

// OllamaURL returns the configured Ollama URL or the default one.
func (c *LLMConfig) OllamaURL() string {
	if c.Ollama.URL != "" {
		return c.Ollama.URL
	}
	return DefaultOllamaURL
}

// OllamaModel returns the configured Ollama model or the default one.
func (c *LLMConfig) OllamaModel() string {
	if c.Ollama.Model != "" {
		return c.Ollama.Model
	}
	return DefaultOllamaModel
}

// OpenRouterModel returns the configured OpenRouter model or the default one.
func (c *LLMConfig) OpenRouterModel() string {
	if c.OpenRouter.Model != "" {
		return c.OpenRouter.Model
	}
	return DefaultOpenRouterModel
}

// configPath is overridable in tests.
var configPath = func() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".odin", "config.json")
}

// ConfigPath returns the location of the user configuration file.
func ConfigPath() string { return configPath() }

// LoadConfig reads ~/.odin/config.json; returns an empty config if missing.
func LoadConfig() Config {
	var cfg Config
	data, err := os.ReadFile(configPath())
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg) // fichier corrompu = config par défaut
	return cfg
}

// SaveConfig writes the configuration to disk.
func SaveConfig(cfg Config) error {
	path := configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
