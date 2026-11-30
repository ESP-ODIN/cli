package internal

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAgentDir_RejectsTraversal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, bad := range []string{"../../Documents", "..", ".", "a/b", `a\b`, "", ".hidden", "Mon Agent", strings.Repeat("a", 65)} {
		if dir, err := AgentDir(bad); err == nil {
			t.Errorf("AgentDir(%q) = %q, want an error", bad, dir)
		}
	}
	for _, ok := range []string{"changelog-agent", "a", "agent_2.0"} {
		dir, err := AgentDir(ok)
		if err != nil || filepath.Base(dir) != ok {
			t.Errorf("AgentDir(%q) = %q, %v", ok, dir, err)
		}
	}
}

func TestValidateSecretName(t *testing.T) {
	for _, ok := range []string{"OPENAI_API_KEY", "GEMINI_API_KEY", "TOKEN2"} {
		if err := ValidateSecretName(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"PATH", "HOME", "SSH_AUTH_SOCK", "OPENROUTER_API_KEY", "DOCKER_HOST",
		"LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "ODIN_LLM_BASE_URL", "GIT_CONFIG_VALUE_0", "lower", "A-B", ""} {
		if err := ValidateSecretName(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if err := ValidateManifest(Agent{Name: "a", Requires: []string{"OK_KEY", "PATH"}}); err == nil {
		t.Error("manifest requesting PATH must be refused")
	}
}

func TestCheckWorkdir(t *testing.T) {
	home := realPath(t.TempDir())
	t.Setenv("HOME", home)
	project := filepath.Join(home, "dev", "project")
	for _, d := range []string{project, filepath.Join(home, ".ssh"), filepath.Join(home, ".odin", "agents", "x")} {
		mkdirAll(t, d)
	}

	if err := CheckWorkdir(project); err != nil {
		t.Errorf("project must be allowed: %v", err)
	}
	refused := []string{"/", home, filepath.Dir(home), filepath.Join(home, ".ssh"), filepath.Join(home, ".odin", "agents", "x")}
	for _, d := range refused {
		if err := CheckWorkdir(d); err == nil {
			t.Errorf("CheckWorkdir(%q) must refuse", d)
		}
	}
	// A symlink to the home directory is still the home directory.
	link := filepath.Join(project, "home-link")
	if os.Symlink(home, link) == nil {
		if err := CheckWorkdir(link); err == nil {
			t.Error("symlink to home must be refused")
		}
	}
}

func TestProtectedPaths(t *testing.T) {
	dir := t.TempDir()
	if got := ProtectedPaths(dir); len(got) != 0 {
		t.Errorf("no repo: %v", got)
	}
	if err := exec.Command("git", "init", "-q", dir).Run(); err != nil {
		t.Skip("git unavailable")
	}
	mkdirAll(t, filepath.Join(dir, ".husky"))
	if err := exec.Command("git", "-C", dir, "config", "core.hooksPath", ".husky").Run(); err != nil {
		t.Fatal(err)
	}

	got := ProtectedPaths(dir)
	want := []string{filepath.Join(dir, ".git"), filepath.Join(dir, ".husky")}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	args := strings.Join(SandboxArgs(SandboxSpec{
		Image: "i", HostDir: dir, Policy: Policy{Files: FilesWrite}, ReadOnly: got,
	}), " ")
	if !strings.Contains(args, filepath.Join(dir, ".git")+":"+ContainerPath(dir)+"/.git:ro") {
		t.Errorf(".git must be mounted read-only over the project: %s", args)
	}
}
