package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ESP-ODIN/cli/internal"
)

func TestMakeAbsolute(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"agent.py", "run.sh"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(""), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	abs := func(f string) string { return shellQuote(filepath.Join(dir, f)) }

	cases := map[string]string{
		"python3 agent.py":        "python3 " + abs("agent.py"),
		"python3 agent.py --flag": "python3 " + abs("agent.py") + " --flag",
		"run.sh --x":              abs("run.sh") + " --x",
		"python3 -m mypkg":        "python3 -m mypkg",
		"python3 /abs/agent.py":   "python3 /abs/agent.py",
		"docker run image:latest": "docker run image:latest",
	}
	// filepath.Join cleans "./run.sh" so it resolves too.
	cases["./run.sh"] = abs("run.sh")

	for in, want := range cases {
		if got := makeAbsolute(in, dir, dir); got != want {
			t.Errorf("makeAbsolute(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMakeAbsolute_InContainer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := makeAbsolute("python ./agent.py --x", dir, "/agent"); got != "python /agent/agent.py --x" {
		t.Errorf("got %q", got)
	}
}

func TestBuildCommand_ForwardsArgsVerbatim(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-specific")
	}
	args := []string{"--dry-run", "with space", "$HOME", "a;echo pwned"}
	out, err := buildCommand(`printf '%s\n'`, args).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if strings.Join(got, "|") != strings.Join(args, "|") {
		t.Errorf("args not forwarded verbatim: %q", got)
	}
}

func TestMissingKeys_IgnoresShellEnv(t *testing.T) {
	t.Setenv("FROM_ENV", "x")
	got := missingKeys([]string{"SAVED", "FROM_ENV"}, map[string]string{"SAVED": "v"})
	if len(got) != 1 || got[0] != "FROM_ENV" {
		t.Errorf("a secret only in the shell must count as missing: %v", got)
	}
}

func TestRunCmd_DoesNotParseAgentFlags(t *testing.T) {
	if err := runCmd.Flags().Parse([]string{"foo", "--dry-run", "-v"}); err != nil {
		t.Fatalf("flags after the agent name must be passed through: %v", err)
	}
	if got := runCmd.Flags().Args(); strings.Join(got, " ") != "foo --dry-run -v" {
		t.Errorf("args = %v", got)
	}
}

func TestResolveInterpreter(t *testing.T) {
	prev := lookPath
	t.Cleanup(func() { lookPath = prev })

	onPath := map[string]bool{}
	lookPath = func(name string) (string, error) {
		if onPath[name] {
			return "/usr/bin/" + name, nil
		}
		return "", os.ErrNotExist
	}

	in := "python '/a b/agent.py' --x"

	onPath["python3"] = true
	if got := resolveInterpreter(in); got != "python3 '/a b/agent.py' --x" {
		t.Errorf("fallback not applied: %q", got)
	}

	onPath["python"] = true
	if got := resolveInterpreter(in); got != in {
		t.Errorf("python available, entrypoint must be unchanged: %q", got)
	}

	if got := resolveInterpreter("node index.js"); got != "node index.js" {
		t.Errorf("unrelated interpreter changed: %q", got)
	}
}

func TestRunAgent_InjectsLLMOnlyWhenDeclared(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-specific")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ODIN_LLM_MODEL", "")
	unsafeNative = true
	t.Cleanup(func() { unsafeNative = false })
	dir, err := internal.AgentDir("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(internal.OpenRouterKeyName, "")

	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b"}]}`))
	}))
	t.Cleanup(ollama.Close)

	out := filepath.Join(t.TempDir(), "env.txt")
	install := func(llm bool) {
		reg := internal.LoadRegistry()
		reg.Agents["a"] = internal.Agent{Name: "a", Run: "env > " + shellQuote(out), LLM: llm}
		if err := internal.SaveRegistry(reg); err != nil {
			t.Fatal(err)
		}
	}
	envOf := func() string {
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// Declared but nothing configured: refuse to run.
	install(true)
	if code := runAgent("a", nil); code != 1 {
		t.Fatalf("exit code without LLM config = %d, want 1", code)
	}

	cfg := internal.Config{LLM: &internal.LLMConfig{
		Provider: internal.ProviderOllama,
		Ollama:   internal.OllamaConfig{URL: ollama.URL, Model: "qwen3:8b"},
	}}
	if err := internal.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if code := runAgent("a", nil); code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if env := envOf(); !strings.Contains(env, "ODIN_LLM_MODEL=qwen3:8b") ||
		!strings.Contains(env, "ODIN_LLM_BASE_URL=http://127.0.0.1:") {
		t.Errorf("LLM env not injected:\n%s", env)
	} else if strings.Contains(env, "ODIN_LLM_BASE_URL="+ollama.URL) {
		t.Errorf("the agent must go through odin's proxy:\n%s", env)
	}

	install(false)
	if code := runAgent("a", nil); code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if env := envOf(); strings.Contains(env, "ODIN_LLM_PROVIDER=") {
		t.Errorf("LLM env injected for an agent without llm = true:\n%s", env)
	}
}

func installFakeAgent(t *testing.T, name, run string) {
	t.Helper()
	dir, err := internal.AgentDir(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.py"), []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := internal.LoadRegistry()
	reg.Agents[name] = internal.Agent{Name: name, Run: run}
	if err := internal.SaveRegistry(reg); err != nil {
		t.Fatal(err)
	}
}

func TestRunAgent_DryRunExecutesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-specific")
	}
	t.Setenv("HOME", t.TempDir())
	unsafeNative, dryRun = true, true
	t.Cleanup(func() { unsafeNative, dryRun = false, false })

	marker := filepath.Join(t.TempDir(), "ran")
	installFakeAgent(t, "a", "touch "+shellQuote(marker))
	if code := runAgent("a", nil); code != 0 {
		t.Fatalf("dry run exit code = %d, want 0", code)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a dry run must not execute the agent")
	}

	// Same setup for real: proves the marker would have been created.
	dryRun = false
	if code := runAgent("a", nil); code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the real run should create the marker: %v", err)
	}
}

// A fake docker records its calls: a sandboxed dry run may query the daemon
// but never build an image or start a container.
func TestRunAgent_DryRunNeverBuildsNorStartsContainer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-specific")
	}
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"$1\" >> '" + log + "'\n[ \"$1\" = version ] && echo 1.0 && exit 0\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dryRun = true
	t.Cleanup(func() { dryRun = false })

	installFakeAgent(t, "a", "python agent.py")
	dir, err := internal.AgentDir("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runAgent("a", []string{"x y"}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(calls)); strings.Join(got, " ") != "version image" {
		t.Errorf("docker calls = %v, want only version and image inspect", got)
	}
}
