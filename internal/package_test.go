package internal

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serveRegistry(t *testing.T, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prev := RegistryURL
	RegistryURL = srv.URL
	t.Cleanup(func() { RegistryURL = prev })
}

const detailTpl = `{"agent":{"id":"a18a2b10-956f-49c5-8d3e-7e8560f37aea","name":"changelog-agent",
"category":"dev","agent_type":"cli","runtime":"python","description":"desc"},
"version":{"id":"1a97bcbf-b72d-4454-9944-1c767c454451","agent_id":"a18a2b10-956f-49c5-8d3e-7e8560f37aea",
"version":"1.2.0","is_stable":true%s}}`

func TestFetchPackage_UsesEmbeddedManifest(t *testing.T) {
	extra := `,"repo_link":"https://github.com/ESP-ODIN/changelog-agent.git",
"manifest_toml":"name = \"changelog-agent\"\nentrypoint = \"python3 agent.py\"\nrequires = [\"GEMINI_API_KEY\"]\n"`
	serveRegistry(t, strings.Replace(detailTpl, "%s", extra, 1))

	a, err := FetchPackage("changelog-agent", "latest")
	if err != nil {
		t.Fatal(err)
	}
	if a.Version != "1.2.0" || a.Repo != "ESP-ODIN/changelog-agent" || a.Run != "python3 agent.py" {
		t.Errorf("unexpected agent: %+v", a)
	}
	// A plain repository link is not pinned: default branch, no checksum.
	if a.Source == nil || a.Source.URL != "https://codeload.github.com/ESP-ODIN/changelog-agent/tar.gz/HEAD" || a.Source.Sha256 != "" {
		t.Errorf("unexpected source: %+v", a.Source)
	}
	if len(a.Requires) != 1 || a.Requires[0] != "GEMINI_API_KEY" {
		t.Errorf("requires not parsed: %v", a.Requires)
	}
}

func TestFetchPackage_NoManifestNoRepo(t *testing.T) {
	serveRegistry(t, strings.Replace(detailTpl, "%s", "", 1))

	a, err := FetchPackage("changelog-agent", "latest")
	if err != nil {
		t.Fatal(err)
	}
	if a.Run != "" || a.Repo != "" || a.Source != nil {
		t.Errorf("expected no entrypoint/repo/source, got %+v", a)
	}
}

func TestFetchPackage_PinnedArchiveInSubdir(t *testing.T) {
	const link = "https://github.com/ESP-ODIN/agents-test/archive/8e68358b1156b6c2ac0f4623fe46db4a2c451ecf.tar.gz"
	extra := `,"repo_link":"` + link + `","sha256":"abc","subdir":"doc-sync","review_status":"pending_review"`
	serveRegistry(t, strings.Replace(detailTpl, "%s", extra, 1))

	a, err := FetchPackage("doc-sync", "latest")
	if err != nil {
		t.Fatal(err)
	}
	want := AgentSource{URL: link, Sha256: "abc", Subdir: "doc-sync"}
	if a.Source == nil || *a.Source != want {
		t.Errorf("source = %+v, want %+v", a.Source, want)
	}
	if a.Repo != "ESP-ODIN/agents-test" || a.ReviewStatus != "pending_review" {
		t.Errorf("unexpected agent: %+v", a)
	}
}

func TestParseRepoSpec(t *testing.T) {
	cases := []struct{ in, repo, subdir string }{
		{"ESP-ODIN/agent", "ESP-ODIN/agent", ""},
		{"ESP-ODIN/agents-test/doc-sync", "ESP-ODIN/agents-test", "doc-sync"},
		{"https://github.com/ESP-ODIN/agents-test/tree/main/agents/doc-sync", "ESP-ODIN/agents-test", "agents/doc-sync"},
		{"github.com/ESP-ODIN/agent.git", "ESP-ODIN/agent", ""},
	}
	for _, c := range cases {
		repo, subdir, err := ParseRepoSpec(c.in)
		if err != nil || repo != c.repo || subdir != c.subdir {
			t.Errorf("ParseRepoSpec(%q) = %q, %q, %v", c.in, repo, subdir, err)
		}
	}
	for _, bad := range []string{"agent", "gitlab.com/a/b", "ESP-ODIN/agents-test/../../etc"} {
		if _, _, err := ParseRepoSpec(bad); err == nil {
			t.Errorf("ParseRepoSpec(%q) should fail", bad)
		}
	}
}

func TestFetchPackage_InvalidManifest(t *testing.T) {
	serveRegistry(t, strings.Replace(detailTpl, "%s", `,"manifest_toml":"entrypoint = "`, 1))

	if _, err := FetchPackage("changelog-agent", "latest"); err == nil {
		t.Fatal("expected an error for an invalid manifest")
	}
}

func TestParseGitHubRepo(t *testing.T) {
	cases := map[string]string{
		"ESP-ODIN/agent":                              "ESP-ODIN/agent",
		"https://github.com/ESP-ODIN/agent":           "ESP-ODIN/agent",
		"https://github.com/ESP-ODIN/agent.git":       "ESP-ODIN/agent",
		"https://www.github.com/ESP-ODIN/agent/":      "ESP-ODIN/agent",
		"git@github.com:ESP-ODIN/agent.git":           "ESP-ODIN/agent",
		"https://github.com/ESP-ODIN/agent/tree/main": "ESP-ODIN/agent",
		"https://gitlab.com/ESP-ODIN/agent":           "",
		"not-a-repo":                                  "",
		"":                                            "",
	}
	for in, want := range cases {
		if got := ParseGitHubRepo(in); got != want {
			t.Errorf("ParseGitHubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}
