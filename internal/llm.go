package internal

import (
	"fmt"
	"os"
	"strings"
)

// LLMEnv is the provider-agnostic contract handed to agents declaring
// `llm = true`: an OpenAI-compatible endpoint, a key and a model.
type LLMEnv struct {
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
}

// Environ returns the ODIN_LLM_* variables to append to the agent's env.
func (e LLMEnv) Environ() []string {
	return []string{
		"ODIN_LLM_PROVIDER=" + e.Provider,
		"ODIN_LLM_BASE_URL=" + e.BaseURL,
		"ODIN_LLM_API_KEY=" + e.APIKey,
		"ODIN_LLM_MODEL=" + e.Model,
	}
}

// LLMError explains why no LLM is usable, with commands that fix it.
type LLMError struct {
	Msg   string
	Hints []string
}

func (e *LLMError) Error() string { return e.Msg }

// ResolveLLM picks the LLM to inject: the configured provider first, then the
// other one as a fallback. warn is non-empty when the fallback is used.
func ResolveLLM(cfg *LLMConfig, keys map[string]string) (env LLMEnv, warn string, err error) {
	if cfg == nil || cfg.Provider == "" {
		return LLMEnv{}, "", &LLMError{
			Msg:   "Cet agent utilise un LLM mais aucun n'est configuré.",
			Hints: []string{"Configurez-en un : odin config llm"},
		}
	}

	order := []string{ProviderOllama, ProviderOpenRouter}
	if cfg.Provider == ProviderOpenRouter {
		order = []string{ProviderOpenRouter, ProviderOllama}
	} else if cfg.Provider != ProviderOllama {
		return LLMEnv{}, "", &LLMError{
			Msg:   fmt.Sprintf("Fournisseur LLM inconnu : %q.", cfg.Provider),
			Hints: []string{"Reconfigurez-le : odin config llm"},
		}
	}

	var primaryErr *LLMError
	for i, p := range order {
		var e LLMEnv
		var perr *LLMError
		switch p {
		case ProviderOllama:
			e, perr = resolveOllama(cfg)
		case ProviderOpenRouter:
			e, perr = resolveOpenRouter(cfg, keys)
		}
		if perr == nil {
			if i > 0 {
				warn = fmt.Sprintf("%s indisponible (%s) — bascule sur %s (%s).",
					providerLabel(order[0]), strings.TrimSuffix(primaryErr.Msg, "."), providerLabel(p), e.Model)
			}
			return e, warn, nil
		}
		if i == 0 {
			primaryErr = perr
		}
	}
	return LLMEnv{}, "", primaryErr
}

func resolveOllama(cfg *LLMConfig) (LLMEnv, *LLMError) {
	url, model := cfg.OllamaURL(), cfg.OllamaModel()
	models, err := OllamaModels(url)
	if err != nil {
		return LLMEnv{}, &LLMError{
			Msg: fmt.Sprintf("Ollama ne répond pas sur %s.", url),
			Hints: []string{
				"Démarrez-le : ollama serve",
				"Pas encore installé ? https://ollama.com/download",
			},
		}
	}
	if !HasOllamaModel(models, model) {
		return LLMEnv{}, &LLMError{
			Msg:   fmt.Sprintf("Le modèle %s n'est pas téléchargé dans Ollama.", model),
			Hints: []string{"Téléchargez-le : ollama pull " + model},
		}
	}
	return LLMEnv{
		Provider: ProviderOllama,
		BaseURL:  strings.TrimRight(url, "/") + "/v1",
		// Ollama ignores the key, but OpenAI SDKs refuse an empty one.
		APIKey: "ollama",
		Model:  model,
	}, nil
}

func resolveOpenRouter(cfg *LLMConfig, keys map[string]string) (LLMEnv, *LLMError) {
	key := keys[OpenRouterKeyName]
	if key == "" {
		key = os.Getenv(OpenRouterKeyName)
	}
	if key == "" {
		return LLMEnv{}, &LLMError{
			Msg:   "Aucune clé OpenRouter enregistrée.",
			Hints: []string{"Ajoutez-la : odin config llm"},
		}
	}
	return LLMEnv{
		Provider: ProviderOpenRouter,
		BaseURL:  OpenRouterURL,
		APIKey:   key,
		Model:    cfg.OpenRouterModel(),
	}, nil
}

func providerLabel(p string) string {
	switch p {
	case ProviderOllama:
		return "Ollama"
	case ProviderOpenRouter:
		return "OpenRouter"
	}
	return p
}
