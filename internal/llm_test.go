package internal

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// fakeOllama serves /api/tags with the given models.
func fakeOllama(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		var parts []string
		for _, m := range models {
			parts = append(parts, `{"name":"`+m+`"}`)
		}
		_, _ = w.Write([]byte(`{"models":[` + strings.Join(parts, ",") + `]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// deadURL returns the URL of a server that is already closed.
func deadURL() string {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

func TestHasOllamaModel(t *testing.T) {
	models := []string{"llama3.2:latest", "qwen3:8b"}
	for want, ok := range map[string]bool{
		"llama3.2":        true,
		"llama3.2:latest": true,
		"qwen3:8b":        true,
		"qwen3":           false,
		"mistral":         false,
	} {
		if got := HasOllamaModel(models, want); got != ok {
			t.Errorf("HasOllamaModel(%q) = %v, want %v", want, got, ok)
		}
	}
}

func TestOllamaModels(t *testing.T) {
	srv := fakeOllama(t, "a:1", "b:latest")
	got, err := OllamaModels(srv.URL + "/")
	if err != nil || strings.Join(got, ",") != "a:1,b:latest" {
		t.Fatalf("OllamaModels = %v, %v", got, err)
	}
	if _, err := OllamaModels(deadURL()); err == nil {
		t.Error("expected an error for an unreachable server")
	}
}

func TestResolveLLM(t *testing.T) {
	t.Setenv(OpenRouterKeyName, "")
	up := fakeOllama(t, "qwen3:8b").URL
	down := deadURL()
	withKey := map[string]string{OpenRouterKeyName: "sk-or"}
	noKey := map[string]string{}

	ollama := func(url, model string) *LLMConfig {
		return &LLMConfig{Provider: ProviderOllama, Ollama: OllamaConfig{URL: url, Model: model}}
	}

	tests := []struct {
		name         string
		cfg          *LLMConfig
		keys         map[string]string
		wantProvider string
		wantWarn     bool
		wantErr      string
	}{
		{"no config", nil, withKey, "", false, "aucun n'est configuré"},
		{"unknown provider", &LLMConfig{Provider: "gemini"}, withKey, "", false, "inconnu"},
		{"ollama ok", ollama(up, "qwen3:8b"), noKey, ProviderOllama, false, ""},
		{"ollama down, fallback openrouter", ollama(down, "qwen3:8b"), withKey, ProviderOpenRouter, true, ""},
		{"ollama down, no fallback", ollama(down, "qwen3:8b"), noKey, "", false, "ne répond pas"},
		{"model missing, fallback openrouter", ollama(up, "mistral"), withKey, ProviderOpenRouter, true, ""},
		{"model missing, no fallback", ollama(up, "mistral"), noKey, "", false, "ollama pull"},
		{"openrouter ok", &LLMConfig{Provider: ProviderOpenRouter}, withKey, ProviderOpenRouter, false, ""},
		{"openrouter no key, fallback ollama",
			&LLMConfig{Provider: ProviderOpenRouter, Ollama: OllamaConfig{URL: up, Model: "qwen3:8b"}},
			noKey, ProviderOllama, true, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, warn, err := ResolveLLM(tt.cfg, tt.keys)
			if tt.wantErr != "" {
				var llmErr *LLMError
				if !errors.As(err, &llmErr) {
					t.Fatalf("want LLMError, got %v", err)
				}
				all := llmErr.Msg + " " + strings.Join(llmErr.Hints, " ")
				if !strings.Contains(all, tt.wantErr) {
					t.Errorf("error %q does not mention %q", all, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if env.Provider != tt.wantProvider {
				t.Errorf("provider = %q, want %q", env.Provider, tt.wantProvider)
			}
			if (warn != "") != tt.wantWarn {
				t.Errorf("warn = %q, wantWarn %v", warn, tt.wantWarn)
			}
		})
	}
}

func TestResolveLLM_Env(t *testing.T) {
	up := fakeOllama(t, "qwen3:8b").URL
	env, _, err := ResolveLLM(&LLMConfig{Provider: ProviderOllama, Ollama: OllamaConfig{URL: up + "/"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ODIN_LLM_PROVIDER=ollama",
		"ODIN_LLM_BASE_URL=" + up + "/v1",
		"ODIN_LLM_API_KEY=ollama",
		"ODIN_LLM_MODEL=" + DefaultOllamaModel,
	}
	if got := env.Environ(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Environ() = %v, want %v", got, want)
	}

	t.Setenv(OpenRouterKeyName, "sk-env")
	env, _, err = ResolveLLM(&LLMConfig{Provider: ProviderOpenRouter}, map[string]string{})
	if err != nil || env.APIKey != "sk-env" || env.BaseURL != OpenRouterURL || env.Model != DefaultOpenRouterModel {
		t.Errorf("openrouter env = %+v, %v", env, err)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	prev := configPath
	t.Cleanup(func() { configPath = prev })
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	configPath = func() string { return path }

	if cfg := LoadConfig(); cfg.LLM != nil {
		t.Fatalf("missing file must give an empty config, got %+v", cfg)
	}
	in := Config{LLM: &LLMConfig{Provider: ProviderOllama, Ollama: OllamaConfig{Model: "llama3.2"}}}
	if err := SaveConfig(in); err != nil {
		t.Fatal(err)
	}
	out := LoadConfig()
	if out.LLM == nil || out.LLM.Provider != ProviderOllama || out.LLM.OllamaModel() != "llama3.2" ||
		out.LLM.OllamaURL() != DefaultOllamaURL {
		t.Errorf("round trip = %+v", out.LLM)
	}
}

func TestParseManifest_LLM(t *testing.T) {
	a, err := ParseManifest("name = \"x\"\nentrypoint = \"python3 agent.py\"\nllm = true\n")
	if err != nil || !a.LLM {
		t.Errorf("llm flag not parsed: %+v, %v", a, err)
	}
}
