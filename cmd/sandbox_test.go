package cmd

import (
	"github.com/ESP-ODIN/cli/internal"
	"strings"
	"testing"
)

func TestEnvNames(t *testing.T) {
	got := envNames([]string{"A=1", "B=x=y", "A=2", "=bad", "C="})
	if strings.Join(got, ",") != "A,B,C" {
		t.Errorf("got %q", got)
	}
}

func TestRunAgent_RefusesWithoutDocker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no docker binary
	installFakeAgent(t, "a", "python agent.py")
	if code := runAgent("a", nil); code != 1 {
		t.Fatalf("exit code without Docker = %d, want 1 (never fall back to native)", code)
	}
}

func TestDisplayPath(t *testing.T) {
	t.Setenv("HOME", "/Users/me")
	cases := map[string]string{
		"/Users/me/repo": "~/repo",
		"/private/tmp/claude-501/very-long-directory-name/session/scratchpad/repo": "/private/…/scratchpad/repo",
		"/Users/me/Documents/Epitech/ESP/some-long-project-name/cli":               "~/…/some-long-project-name/cli",
	}
	for in, want := range cases {
		if got := displayPath(in); got != want {
			t.Errorf("displayPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunAgent_RefusesInvalidName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reg := internal.LoadRegistry()
	reg.Agents["../evil"] = internal.Agent{Name: "../evil", Run: "true"}
	if err := internal.SaveRegistry(reg); err != nil {
		t.Fatal(err)
	}
	if code := runAgent("../evil", nil); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

func TestCappedBuffer(t *testing.T) {
	b := &cappedBuffer{max: 5}
	for _, s := range []string{"abc", "defg", "h"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v: must not fail, the agent would see a broken pipe", s, n, err)
		}
	}
	if b.String() != "abcde" || !b.truncated {
		t.Errorf("got %q truncated=%v", b.String(), b.truncated)
	}
}
