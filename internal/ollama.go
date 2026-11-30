package internal

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ollamaClient uses a short timeout: the check runs before every LLM agent
// and must not stall `odin run` when Ollama is down.
var ollamaClient = &http.Client{Timeout: 2 * time.Second}

// OllamaModels returns the models pulled on the Ollama server at baseURL.
// An error means the server is not reachable.
func OllamaModels(baseURL string) ([]string, error) {
	resp, err := ollamaClient.Get(strings.TrimRight(baseURL, "/") + "/api/tags")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama a répondu %d", resp.StatusCode)
	}
	var body struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("réponse ollama invalide : %w", err)
	}
	names := make([]string, 0, len(body.Models))
	for _, m := range body.Models {
		names = append(names, m.Name)
	}
	return names, nil
}

// HasOllamaModel reports whether want is in models, treating "name" and
// "name:latest" as the same model.
func HasOllamaModel(models []string, want string) bool {
	norm := func(s string) string {
		if !strings.Contains(s, ":") {
			return s + ":latest"
		}
		return s
	}
	for _, m := range models {
		if norm(m) == norm(want) {
			return true
		}
	}
	return false
}
