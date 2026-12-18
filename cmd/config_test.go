package cmd

import (
	"bufio"
	"strings"
	"testing"

	"github.com/ESP-ODIN/cli/internal"
)

func TestPromptBudget(t *testing.T) {
	for _, c := range []struct {
		name, input string
		tokens      int
		cost        float64
		wantErr     bool
	}{
		{"tokens", "1\n50 000\n", 50000, 0.2, false},
		{"default choice", "\n2000\n", 2000, 0.2, false},
		{"keep current", "1\n\n", 1000, 0.2, false},
		{"cost with a comma", "2\n0,50\n", 1000, 0.5, false},
		{"remove one", "1\n0\n", 0, 0.2, false},
		{"remove all", "3\n", 0, 0, false},
		{"unknown choice", "9\n", 1000, 0.2, true},
		{"not a number", "1\nabc\n", 1000, 0.2, true},
		{"infinite cost", "2\ninf\n", 1000, 0.2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			llm := &internal.LLMConfig{Provider: internal.ProviderOllama, MaxTokens: 1000, MaxCost: 0.2}
			err := promptBudget(bufio.NewReader(strings.NewReader(c.input)), llm)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, c.wantErr)
			}
			if llm.MaxTokens != c.tokens || llm.MaxCost != c.cost {
				t.Errorf("got %d tokens, %v $, want %d, %v", llm.MaxTokens, llm.MaxCost, c.tokens, c.cost)
			}
		})
	}
}
