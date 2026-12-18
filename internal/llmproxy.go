package internal

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The LLM proxy runs on the host for the duration of one agent run. The agent
// only knows the proxy's address and a single-use token: odin counts what it
// consumes, enforces the budget, and the real API key never reaches it.

const (
	maxLLMRequest  = 32 << 20
	maxLLMResponse = 64 << 20
	// bytesPerToken is a rough estimate, used before a call and when the
	// provider does not report its usage.
	bytesPerToken = 4
)

// Budget caps what one run may consume. Zero means no limit.
type Budget struct {
	MaxTokens int
	MaxCost   float64 // US dollars, as billed by OpenRouter
}

// Validate rejects negative limits.
func (b Budget) Validate() error {
	// Written so that NaN is refused too.
	if b.MaxTokens < 0 || !(b.MaxCost >= 0) {
		return fmt.Errorf("plafond invalide : une valeur positive est attendue (0 = sans plafond)")
	}
	return nil
}

// Limited reports whether any limit is set.
func (b Budget) Limited() bool { return b.MaxTokens > 0 || b.MaxCost > 0 }

// LLMUsage is what a run consumed so far.
type LLMUsage struct {
	Calls  int
	Tokens int
	Cost   float64
	// Estimated: at least one answer came without its token count.
	Estimated bool
	// CostUnknown: at least one paid answer came without its cost.
	CostUnknown bool
	// Blocked: a call was refused because of the budget.
	Blocked bool
}

// LLMProxy relays an agent's LLM calls to the real provider.
type LLMProxy struct {
	upstream LLMEnv
	budget   Budget
	token    string
	addr     string
	server   *http.Server
	// turn serialises calls when a budget is set: parallel calls would each
	// be allowed to spend the whole remainder.
	turn chan struct{}

	mu    sync.Mutex
	usage LLMUsage
}

// StartLLMProxy starts a proxy to upstream, listening on host.
func StartLLMProxy(upstream LLMEnv, budget Budget, host string) (*LLMProxy, error) {
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, fmt.Errorf("relais LLM : %w", err)
	}
	p := &LLMProxy{
		upstream: upstream,
		budget:   budget,
		token:    "odin-" + hex.EncodeToString(secret),
		addr:     ln.Addr().String(),
		turn:     make(chan struct{}, 1),
	}
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	// Serve returns when Close is called.
	go func() { _ = p.server.Serve(ln) }()
	return p, nil
}

// SandboxProxyHost is the host address a container can reach the proxy on.
// Docker Desktop and OrbStack forward host.docker.internal to the loopback;
// plain Docker on Linux maps it to the bridge's gateway.
func SandboxProxyHost() string {
	const loopback = "127.0.0.1"
	if runtime.GOOS != "linux" {
		return loopback
	}
	out, err := exec.Command(dockerCommand, "network", "inspect", "bridge",
		"--format", "{{(index .IPAM.Config 0).Gateway}}").Output()
	if err != nil {
		return loopback
	}
	gateway := strings.TrimSpace(string(out))
	if net.ParseIP(gateway) == nil {
		return loopback
	}
	// Docker Desktop on Linux: the gateway lives in its VM, not here.
	ln, err := net.Listen("tcp", net.JoinHostPort(gateway, "0"))
	if err != nil {
		return loopback
	}
	_ = ln.Close() // simple test d'écoute
	return gateway
}

// Env is the LLM contract to hand to the agent instead of the real one.
func (p *LLMProxy) Env() LLMEnv {
	return LLMEnv{
		Provider: p.upstream.Provider,
		BaseURL:  "http://" + p.addr + "/v1",
		APIKey:   p.token,
		Model:    p.upstream.Model,
	}
}

// Usage returns what was consumed so far.
func (p *LLMProxy) Usage() LLMUsage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.usage
}

// Close stops the proxy and cuts pending calls.
func (p *LLMProxy) Close() { _ = p.server.Close() }

// llmError answers in the OpenAI error format, which SDKs show to the user.
func llmError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Client parti : plus personne à prévenir.
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"message": msg, "type": code, "code": code},
	})
}

func (p *LLMProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(token), []byte(p.token)) != 1 {
		llmError(w, http.StatusUnauthorized, "invalid_api_key", "odin : jeton LLM invalide")
		return
	}
	// Only endpoints whose usage odin can count: anything else would be a way
	// around the budget.
	path := strings.TrimPrefix(r.URL.Path, "/v1")
	switch {
	case r.Method == http.MethodGet && path == "/models":
		p.relayModels(w, r)
	case r.Method == http.MethodPost && (path == "/chat/completions" || path == "/completions" || path == "/embeddings"):
		p.relayCall(w, r, path)
	default:
		llmError(w, http.StatusNotFound, "unsupported_endpoint",
			"odin : seuls /chat/completions, /completions, /embeddings et /models sont disponibles")
	}
}

func (p *LLMProxy) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.upstream.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.upstream.APIKey)
	return http.DefaultClient.Do(req)
}

func (p *LLMProxy) relayModels(w http.ResponseWriter, r *http.Request) {
	resp, err := p.send(r.Context(), http.MethodGet, "/models", nil)
	if err != nil {
		llmError(w, http.StatusBadGateway, "upstream_error", "odin : le LLM ne répond pas")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body) // client parti : rien à faire
}

func (p *LLMProxy) relayCall(w http.ResponseWriter, r *http.Request, path string) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLLMRequest))
	if err != nil {
		llmError(w, http.StatusRequestEntityTooLarge, "invalid_request", "odin : requête LLM illisible ou trop grande")
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		llmError(w, http.StatusBadRequest, "invalid_request", "odin : requête LLM invalide")
		return
	}

	if p.budget.Limited() {
		select {
		case p.turn <- struct{}{}:
			defer func() { <-p.turn }()
		case <-r.Context().Done():
			return
		}
	}
	promptEstimate := len(raw)/bytesPerToken + 1
	if msg := p.applyBudget(body, path, promptEstimate); msg != "" {
		p.mu.Lock()
		p.usage.Blocked = true
		p.mu.Unlock()
		// 402 and not 429: SDKs retry a 429.
		llmError(w, http.StatusPaymentRequired, "budget_exceeded", "odin : "+msg)
		return
	}
	stream, hideUsage := askForUsage(body, p.upstream.Provider)
	raw, err = json.Marshal(body)
	if err != nil {
		llmError(w, http.StatusBadRequest, "invalid_request", "odin : requête LLM invalide")
		return
	}

	resp, err := p.send(r.Context(), http.MethodPost, path, raw)
	if err != nil {
		llmError(w, http.StatusBadGateway, "upstream_error", "odin : le LLM ne répond pas")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	if after := resp.Header.Get("Retry-After"); after != "" {
		w.Header().Set("Retry-After", after)
	}

	if stream && resp.StatusCode == http.StatusOK {
		w.WriteHeader(resp.StatusCode)
		usage, chunks := relayStream(w, resp.Body, hideUsage)
		p.record(usage, promptEstimate+chunks)
		return
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxLLMResponse))
	if resp.StatusCode == http.StatusOK {
		var parsed struct {
			Usage *usageReport `json:"usage"`
		}
		_ = json.Unmarshal(answer, &parsed) // sans usage lisible : estimation
		p.record(parsed.Usage, promptEstimate+len(answer)/bytesPerToken)
	}
	if err != nil {
		llmError(w, http.StatusBadGateway, "upstream_error", "odin : réponse du LLM interrompue")
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(answer) // client parti : rien à faire
}

// applyBudget refuses a call the budget cannot pay for, with the reason, or
// shortens the answer it may get to what is left.
func (p *LLMProxy) applyBudget(body map[string]json.RawMessage, path string, promptEstimate int) string {
	used := p.Usage()
	if p.budget.MaxCost > 0 {
		if used.Cost >= p.budget.MaxCost {
			return fmt.Sprintf("plafond de %s atteint", FormatCost(p.budget.MaxCost))
		}
		if used.CostUnknown {
			return "coût d'un appel inconnu, plafond de coût impossible à garantir"
		}
	}
	if p.budget.MaxTokens == 0 {
		return ""
	}
	left := p.budget.MaxTokens - used.Tokens
	if left <= 0 {
		return fmt.Sprintf("plafond de %s tokens atteint", FormatCount(p.budget.MaxTokens))
	}
	room := left - promptEstimate
	if room <= 0 {
		return fmt.Sprintf("appel trop long (~%s tokens) pour le plafond : il en reste %s sur %s",
			FormatCount(promptEstimate), FormatCount(left), FormatCount(p.budget.MaxTokens))
	}
	if path == "/embeddings" {
		return "" // no generated tokens to limit
	}
	// Several answers share what is left.
	for _, field := range []string{"n", "best_of"} {
		if n, ok := intField(body, field); ok && n > 1 {
			room = max(1, room/n)
		}
	}
	limited := false
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := intField(body, field); ok {
			limited = true
			if v <= 0 || v > room {
				body[field] = json.RawMessage(fmt.Sprint(room))
			}
		}
	}
	if !limited {
		body["max_tokens"] = json.RawMessage(fmt.Sprint(room))
	}
	return ""
}

func intField(body map[string]json.RawMessage, name string) (int, bool) {
	var v *float64
	if err := json.Unmarshal(body[name], &v); err != nil || v == nil {
		return 0, false
	}
	return int(*v), true
}

// askForUsage makes the provider report its usage. hideUsage is true when the
// agent did not ask for the extra stream chunk this adds: code reading
// choices[0] would crash on it.
func askForUsage(body map[string]json.RawMessage, provider string) (stream, hideUsage bool) {
	if provider == ProviderOpenRouter {
		body["usage"] = json.RawMessage(`{"include":true}`)
	}
	_ = json.Unmarshal(body["stream"], &stream) // absent = pas de streaming
	if !stream {
		return false, false
	}
	options := map[string]json.RawMessage{}
	if err := json.Unmarshal(body["stream_options"], &options); err != nil || options == nil {
		options = map[string]json.RawMessage{}
	}
	var asked bool
	_ = json.Unmarshal(options["include_usage"], &asked) // absent = non demandé
	options["include_usage"] = json.RawMessage("true")
	if data, err := json.Marshal(options); err == nil {
		body["stream_options"] = data
	}
	return true, !asked
}

type usageReport struct {
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	TotalTokens      int      `json:"total_tokens"`
	Cost             *float64 `json:"cost"`
}

// relayStream copies server-sent events as they come. It returns the usage
// reported, if any, and the number of chunks (about one token each).
func relayStream(w http.ResponseWriter, body io.Reader, hideUsage bool) (*usageReport, int) {
	var usage *usageReport
	chunks := 0
	skipBlank := false
	flusher := http.NewResponseController(w)
	in := bufio.NewReader(body)
	for {
		line, err := in.ReadBytes('\n')
		data, isData := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		blank := len(bytes.TrimSpace(line)) == 0
		drop := blank && skipBlank
		skipBlank = false
		if isData {
			var chunk struct {
				Choices []json.RawMessage `json:"choices"`
				Usage   *usageReport      `json:"usage"`
			}
			if json.Unmarshal(data, &chunk) == nil {
				if chunk.Usage != nil {
					usage = chunk.Usage
				}
				if len(chunk.Choices) > 0 {
					chunks++
				} else if chunk.Usage != nil && hideUsage {
					drop, skipBlank = true, true
				}
			}
		}
		if !drop && len(line) > 0 {
			if _, werr := w.Write(line); werr != nil {
				return usage, chunks // the agent hung up
			}
			if blank {
				_ = flusher.Flush() // au pire, l'affichage est moins fluide
			}
		}
		if err != nil {
			return usage, chunks
		}
	}
}

// record adds a call to the run's usage, from the provider's report or from
// estimate when there is none.
func (p *LLMProxy) record(u *usageReport, estimate int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.usage.Calls++
	tokens := 0
	if u != nil {
		tokens = max(u.TotalTokens, u.PromptTokens+u.CompletionTokens)
	}
	if tokens <= 0 {
		tokens = estimate
		p.usage.Estimated = true
	}
	p.usage.Tokens += tokens
	if p.upstream.Provider == ProviderOllama {
		return // local: free
	}
	if u == nil || u.Cost == nil {
		p.usage.CostUnknown = true
		return
	}
	p.usage.Cost += max(0, *u.Cost)
}

// FormatCount prints a number the French way: "12 500".
func FormatCount(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	return s
}

// FormatCost prints dollars with the precision small LLM costs need.
func FormatCost(c float64) string {
	format := "%.2f $"
	if c > 0 && c < 0.1 {
		format = "%.4f $"
	}
	return strings.Replace(fmt.Sprintf(format, c), ".", ",", 1)
}
