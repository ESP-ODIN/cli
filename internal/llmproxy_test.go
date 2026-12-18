package internal

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeLLM answers every call with a fixed body and records the requests.
type fakeLLM struct {
	mu     sync.Mutex
	bodies []map[string]any
	auth   string
}

func (f *fakeLLM) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

func startProxy(t *testing.T, provider string, b Budget, answer string) (*LLMProxy, *fakeLLM) {
	t.Helper()
	f := &fakeLLM{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body) // GET sans corps
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.auth = r.Header.Get("Authorization")
		f.mu.Unlock()
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(up.Close)
	p, err := StartLLMProxy(LLMEnv{Provider: provider, BaseURL: up.URL, APIKey: "real-key", Model: "m"}, b, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p, f
}

func call(t *testing.T, p *LLMProxy, path, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, p.Env().BaseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(out)
}

func TestLLMProxy_KeepsTheRealKey(t *testing.T) {
	p, f := startProxy(t, ProviderOpenRouter, Budget{}, `{"usage":{"total_tokens":10,"cost":0.01}}`)
	if strings.Contains(strings.Join(p.Env().Environ(), " "), "real-key") {
		t.Error("the agent's environment contains the real key")
	}
	if code, _ := call(t, p, "/chat/completions", "wrong", `{}`); code != http.StatusUnauthorized {
		t.Errorf("wrong token: status %d, want 401", code)
	}
	if f.calls() != 0 {
		t.Error("an unauthenticated call reached the provider")
	}
	if code, _ := call(t, p, "/chat/completions", p.token, `{}`); code != 200 {
		t.Errorf("status %d, want 200", code)
	}
	if f.auth != "Bearer real-key" {
		t.Errorf("provider got %q", f.auth)
	}
	// An endpoint odin cannot count would bypass the budget.
	if code, _ := call(t, p, "/responses", p.token, `{}`); code != http.StatusNotFound {
		t.Errorf("uncounted endpoint: status %d, want 404", code)
	}
}

func TestLLMProxy_TokenBudget(t *testing.T) {
	p, f := startProxy(t, ProviderOllama, Budget{MaxTokens: 1000}, `{"usage":{"prompt_tokens":400,"completion_tokens":200}}`)
	body := `{"max_tokens":5000}`
	for range 2 {
		if code, _ := call(t, p, "/chat/completions", p.token, body); code != 200 {
			t.Fatalf("status %d, want 200", code)
		}
	}
	code, out := call(t, p, "/chat/completions", p.token, body)
	if code != http.StatusPaymentRequired || !strings.Contains(out, "plafond") {
		t.Errorf("over budget: %d %s", code, out)
	}
	if f.calls() != 2 {
		t.Errorf("provider got %d calls, want 2", f.calls())
	}
	// The answer is shortened to what is left: 1000, then 400, minus the prompt.
	for i, limit := range []float64{1000, 400} {
		if got := f.bodies[i]["max_tokens"].(float64); got >= limit || got < limit-20 {
			t.Errorf("call %d: max_tokens = %v, want just under %v", i, got, limit)
		}
	}
	if u := p.Usage(); u.Tokens != 1200 || u.Calls != 2 || !u.Blocked || u.CostUnknown {
		t.Errorf("usage = %+v", u)
	}
}

func TestLLMProxy_ShortensEveryAnswerField(t *testing.T) {
	p, f := startProxy(t, ProviderOllama, Budget{MaxTokens: 1000}, `{"usage":{"total_tokens":1}}`)
	for i, c := range []struct {
		body, field string
		max         float64
	}{
		{`{}`, "max_tokens", 1000},
		{`{"max_tokens":null}`, "max_tokens", 1000},
		{`{"max_tokens":-1}`, "max_tokens", 1000},
		{`{"max_completion_tokens":99999}`, "max_completion_tokens", 1000},
		{`{"n":4}`, "max_tokens", 250},
		{`{"max_tokens":7}`, "max_tokens", 7},
	} {
		if code, out := call(t, p, "/chat/completions", p.token, c.body); code != 200 {
			t.Fatalf("%s: %d %s", c.body, code, out)
		}
		if got, ok := f.bodies[i][c.field].(float64); !ok || got <= 0 || got > c.max {
			t.Errorf("%s: %s = %v, want in ]0, %v]", c.body, c.field, f.bodies[i][c.field], c.max)
		}
	}
}

func TestLLMProxy_RefusesPromptOverBudget(t *testing.T) {
	p, f := startProxy(t, ProviderOllama, Budget{MaxTokens: 100}, `{}`)
	body := fmt.Sprintf(`{"messages":%q}`, strings.Repeat("x", 1000))
	if code, _ := call(t, p, "/chat/completions", p.token, body); code != http.StatusPaymentRequired {
		t.Errorf("status %d, want 402", code)
	}
	if f.calls() != 0 {
		t.Error("the call reached the provider")
	}
}

func TestLLMProxy_ParallelCallsShareTheBudget(t *testing.T) {
	p, f := startProxy(t, ProviderOllama, Budget{MaxTokens: 1000}, `{"usage":{"total_tokens":600}}`)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodPost, p.Env().BaseURL+"/chat/completions", strings.NewReader(`{}`))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+p.token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			_ = resp.Body.Close()
		}()
	}
	wg.Wait()
	if f.calls() != 2 {
		t.Errorf("provider got %d calls, want 2", f.calls())
	}
}

func TestLLMProxy_CostBudget(t *testing.T) {
	p, f := startProxy(t, ProviderOpenRouter, Budget{MaxCost: 0.05}, `{"usage":{"total_tokens":10,"cost":0.03}}`)
	var codes []int
	for range 3 {
		code, _ := call(t, p, "/chat/completions", p.token, `{}`)
		codes = append(codes, code)
	}
	if fmt.Sprint(codes) != "[200 200 402]" || f.calls() != 2 {
		t.Errorf("codes = %v, provider calls = %d", codes, f.calls())
	}
}

// Without a reported cost the limit cannot be guaranteed: stop there.
func TestLLMProxy_UnknownCostStopsCostBudget(t *testing.T) {
	p, _ := startProxy(t, ProviderOpenRouter, Budget{MaxCost: 1}, `{"usage":{"total_tokens":10}}`)
	first, _ := call(t, p, "/chat/completions", p.token, `{}`)
	second, _ := call(t, p, "/chat/completions", p.token, `{}`)
	if first != 200 || second != http.StatusPaymentRequired {
		t.Errorf("codes = %d, %d, want 200, 402", first, second)
	}
}

func TestLLMProxy_Stream(t *testing.T) {
	const events = "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"total_tokens\":42}}\n\n" +
		"data: [DONE]\n\n"
	p, f := startProxy(t, ProviderOllama, Budget{}, events)

	_, out := call(t, p, "/chat/completions", p.token, `{"stream":true}`)
	if want := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: [DONE]\n\n"; out != want {
		t.Errorf("the usage chunk the agent did not ask for must be hidden, got:\n%s", out)
	}
	if opts, _ := f.bodies[0]["stream_options"].(map[string]any); opts["include_usage"] != true {
		t.Errorf("usage not requested from the provider: %v", f.bodies[0])
	}
	_, out = call(t, p, "/chat/completions", p.token, `{"stream":true,"stream_options":{"include_usage":true}}`)
	if out != events {
		t.Errorf("the agent asked for the usage chunk, got:\n%s", out)
	}
	if u := p.Usage(); u.Tokens != 84 || u.Estimated {
		t.Errorf("usage = %+v, want 84 exact tokens", u)
	}
}

func TestLLMProxy_EstimatesMissingUsage(t *testing.T) {
	p, _ := startProxy(t, ProviderOllama, Budget{}, `{"choices":[]}`)
	call(t, p, "/chat/completions", p.token, `{}`)
	if u := p.Usage(); u.Tokens == 0 || !u.Estimated {
		t.Errorf("usage = %+v, want an estimate", u)
	}
}

func TestBudgetValidate(t *testing.T) {
	for _, b := range []Budget{{MaxTokens: -1}, {MaxCost: -0.1}, {MaxCost: math.NaN()}} {
		if b.Validate() == nil {
			t.Errorf("%+v must be refused", b)
		}
	}
	if err := (Budget{MaxTokens: 10, MaxCost: 0.5}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestFormatCountAndCost(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1 000", 1234567: "1 234 567"} {
		if got := FormatCount(n); got != want {
			t.Errorf("FormatCount(%d) = %q, want %q", n, got, want)
		}
	}
	for c, want := range map[float64]string{0: "0,00 $", 0.0012: "0,0012 $", 0.5: "0,50 $"} {
		if got := FormatCost(c); got != want {
			t.Errorf("FormatCost(%v) = %q, want %q", c, got, want)
		}
	}
}
