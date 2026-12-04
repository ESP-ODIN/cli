package internal

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// writeFile creates path (and its parents) or fails the test.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAgentImage(t *testing.T) {
	if got := AgentImage("Mon Premier Agent", "abc123"); got != "odin-agent/mon-premier-agent:abc123" {
		t.Errorf("got %q", got)
	}
	if got := ImageRepo("!!!"); got != "odin-agent/agent" {
		t.Errorf("got %q", got)
	}
}

func TestContainerURL(t *testing.T) {
	cases := map[string]string{
		"http://localhost:11434/v1":    "http://host.docker.internal:11434/v1",
		"http://127.0.0.1:11434/v1":    "http://host.docker.internal:11434/v1",
		"http://[::1]:11434/v1":        "http://host.docker.internal:11434/v1",
		"http://localhost/v1":          "http://host.docker.internal/v1",
		"https://openrouter.ai/api/v1": "https://openrouter.ai/api/v1",
		"http://192.168.1.10:11434/v1": "http://192.168.1.10:11434/v1",
		"not a url":                    "not a url",
	}
	for in, want := range cases {
		if got := ContainerURL(in); got != want {
			t.Errorf("ContainerURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAgentLanguage(t *testing.T) {
	dir := t.TempDir()
	if _, err := AgentLanguage(Agent{}, dir); err == nil {
		t.Error("expected an error without language nor deps file")
	}
	if l, err := AgentLanguage(Agent{Language: "Python"}, dir); err != nil || l != "python" {
		t.Errorf("declared language: %q, %v", l, err)
	}
	if _, err := AgentLanguage(Agent{Language: "cobol"}, dir); err == nil {
		t.Error("unsupported language must fail")
	}
	writeFile(t, filepath.Join(dir, "package.json"), "{}")
	if l, _ := AgentLanguage(Agent{}, dir); l != "node" {
		t.Errorf("detected %q, want node", l)
	}
}

func tarFiles(t *testing.T, data []byte) map[string]string {
	t.Helper()
	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = string(b)
	}
}

func TestBuildContext(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) { writeFile(t, filepath.Join(dir, name), content) }
	write("agent.py", "print(1)")
	write("requirements.txt", "openai")
	write("lib/util.py", "x = 1")
	write("Dockerfile", "FROM evil")
	write(".env", "SECRET=1")
	write(".git/config", "x")
	write(".venv/bin/python", "x")

	data, hash, err := BuildContext(dir, "python")
	if err != nil {
		t.Fatal(err)
	}
	files := tarFiles(t, data)
	for _, want := range []string{"agent.py", "requirements.txt", "lib/util.py"} {
		if _, ok := files[want]; !ok {
			t.Errorf("%s missing from context", want)
		}
	}
	for _, name := range []string{".env", ".git/config", ".venv/bin/python"} {
		if _, ok := files[name]; ok {
			t.Errorf("%s must not enter the image", name)
		}
	}
	df := files["Dockerfile"]
	if !strings.HasPrefix(df, "FROM python:3.12-slim") || !strings.Contains(df, "pip install") {
		t.Errorf("the agent's Dockerfile must be replaced by odin's:\n%s", df)
	}

	_, again, _ := BuildContext(dir, "python")
	if again != hash {
		t.Error("hash must be deterministic")
	}
	write("agent.py", "print(2)")
	if _, changed, _ := BuildContext(dir, "python"); changed == hash {
		t.Error("hash must change with the code")
	}
}

func TestSandboxArgs(t *testing.T) {
	spec := SandboxSpec{
		Image:   "odin-agent/a:1",
		Policy:  Policy{Files: FilesWrite, Network: NetworkInternet},
		HostDir: "/home/me/repo",
		Env:     []string{"ODIN_LLM_API_KEY"},
		Command: []string{"sh", "-c", "python /agent/agent.py"},
		TTY:     true,
	}
	args := SandboxArgs(spec)
	joined := strings.Join(args, " ")

	for _, want := range []string{"--rm", "-t", "--read-only", "--cap-drop ALL", "--security-opt no-new-privileges", "--pids-limit", "--memory"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q: %s", want, joined)
		}
	}
	if !strings.Contains(joined, "-e ODIN_LLM_API_KEY ") {
		t.Errorf("env must be forwarded by name: %s", joined)
	}
	if !strings.HasSuffix(joined, "odin-agent/a:1 sh -c python /agent/agent.py") {
		t.Errorf("image and command must come last: %s", joined)
	}
	if strings.Contains(joined, "--network none") {
		t.Errorf("internet permission must keep the network: %s", joined)
	}
	if runtime.GOOS != "windows" && (!strings.Contains(joined, "-v /home/me/repo:/home/me/repo ") || !strings.Contains(joined, "-w /home/me/repo")) {
		t.Errorf("cwd not mounted read-write at the same path: %s", joined)
	}

	spec.Policy = Policy{Files: FilesRead}
	joined = strings.Join(SandboxArgs(spec), " ")
	if runtime.GOOS != "windows" && !strings.Contains(joined, "/home/me/repo:/home/me/repo:ro") {
		t.Errorf("read_files must mount read-only: %s", joined)
	}
	if !strings.Contains(joined, "--network none") {
		t.Errorf("no internet nor LLM: network must be cut: %s", joined)
	}

	spec.Policy = Policy{}
	args = SandboxArgs(spec)
	if slices.Contains(args, "-v") || !strings.Contains(strings.Join(args, " "), "-w /tmp") {
		t.Errorf("no file permission: nothing mounted: %v", args)
	}
	spec.TTY = false
	if slices.Contains(SandboxArgs(spec), "-t") {
		t.Error("-t must be omitted without a TTY")
	}
}

func TestSandboxArgs_NamesContainer(t *testing.T) {
	name := ContainerName("Doc Sync")
	if !regexp.MustCompile(`^odin-doc-sync-[0-9a-f]{8}$`).MatchString(name) {
		t.Fatalf("ContainerName = %q", name)
	}
	args := strings.Join(SandboxArgs(SandboxSpec{Image: "img", Name: name}), " ")
	if !strings.Contains(args, "--rm -i --name "+name+" ") {
		t.Errorf("args = %s", args)
	}
	if first, second := ContainerName("a"), ContainerName("a"); first == second {
		t.Error("two runs share a container name")
	}
}

func TestPolicyFor(t *testing.T) {
	p := PolicyFor(Agent{Permissions: []string{"read_files", "write_files", "internet", "execute_code", "root"}})
	if p.Files != FilesWrite || p.Network != NetworkInternet || !slices.Equal(p.Unknown, []string{"root"}) {
		t.Errorf("got %+v", p)
	}
	if p := PolicyFor(Agent{Permissions: []string{"read_files"}}); p.Files != FilesRead || p.Network != NetworkNone {
		t.Errorf("got %+v", p)
	}
	if p := PolicyFor(Agent{LLM: true}); p.Files != FilesNone || p.Network != NetworkLLM {
		t.Errorf("llm only: got %+v", p)
	}
}

func TestWithLocalManifest(t *testing.T) {
	dir := t.TempDir()
	base := Agent{Name: "a", Version: "1.0.0", Run: "old", Requires: []string{"K"}}
	if got := WithLocalManifest(base, dir); got.Run != "old" {
		t.Error("no local manifest: agent must be unchanged")
	}
	writeFile(t, filepath.Join(dir, "manifest.toml"),
		"version = \"1.1.0\"\nentrypoint = \"python agent.py\"\nlanguage = \"python\"\nllm = true\npermissions = [\"read_files\"]\n")
	got := WithLocalManifest(base, dir)
	if got.Run != "python agent.py" || got.Version != "1.1.0" || got.Language != "python" ||
		!got.LLM || len(got.Requires) != 0 || !slices.Equal(got.Permissions, []string{"read_files"}) {
		t.Errorf("got %+v", got)
	}
}
