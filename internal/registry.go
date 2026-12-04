package internal

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/google/uuid"
)

// RegistryURL is the base URL of the ODIN marketplace backend.
// Override at build time: -ldflags "-X github.com/ESP-ODIN/cli/internal.RegistryURL=https://..."
// or at run time with the ODIN_REGISTRY_URL environment variable.
var RegistryURL = "http://localhost:8081"

func registryURL() string {
	if u := strings.TrimSpace(os.Getenv("ODIN_REGISTRY_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return RegistryURL
}

// Agent represents an installed agent.
type Agent struct {
	Name        string `json:"name"        toml:"name"`
	Version     string `json:"version"     toml:"version"`
	Description string `json:"description" toml:"description"`
	// Repo is the GitHub "owner/repo" where the agent's manifest lives.
	Repo string `json:"repo" toml:"repo"`
	// Run is the shell command to execute the agent.
	Run      string   `json:"run"      toml:"entrypoint"`
	Requires []string `json:"requires,omitempty" toml:"requires"`
	// LLM marks agents that expect `odin run` to inject an LLM through the
	// ODIN_LLM_* variables (manifest: `llm = true`).
	LLM bool `json:"llm,omitempty" toml:"llm"`
	// Language selects the sandbox base image (python, node).
	Language string `json:"language,omitempty" toml:"language"`
	// Permissions opens parts of the sandbox (see permissions.go).
	Permissions []string `json:"permissions,omitempty" toml:"permissions"`
	// Fields from the marketplace API
	ID        string `json:"id,omitempty"`
	Category  string `json:"category,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	Runtime   string `json:"runtime,omitempty"`
	// Marketplace metadata, only populated by search results.
	IsOfficialPick bool `json:"is_official_pick,omitempty" toml:"-"`
	DownloadsCount int  `json:"downloads_count,omitempty"  toml:"-"`
	// LatestVersion is the latest published version, only populated by
	// search results ("" = nothing installable yet).
	LatestVersion string `json:"-" toml:"-"`
	// Source is where the agent's code is downloaded from.
	Source *AgentSource `json:"source,omitempty" toml:"-"`
	// ReviewStatus of the installed version in the marketplace.
	ReviewStatus string `json:"review_status,omitempty" toml:"-"`
}

// Registry is the local list of installed agents persisted at ~/.odin/registry.json.
type Registry struct {
	Agents map[string]Agent `json:"agents"`
}

// --- backend DTO types (mirror marketplace models) ---

type backendAgent struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Category       string    `json:"category"`
	AgentType      string    `json:"agent_type"`
	Runtime        string    `json:"runtime"`
	Description    *string   `json:"description"`
	IsOfficialPick bool      `json:"is_official_pick"`
	DownloadsCount int       `json:"downloads_count"`
	Version        *string   `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type backendAgentVersion struct {
	ID       uuid.UUID `json:"id"`
	AgentID  uuid.UUID `json:"agent_id"`
	Version  string    `json:"version"`
	IsStable bool      `json:"is_stable"`
	RepoLink *string   `json:"repo_link"`
	// Sha256 of the archive behind RepoLink.
	Sha256 string `json:"sha256"`
	// Subdir is the agent's folder inside the repository (monorepos).
	Subdir       *string `json:"subdir"`
	ReviewStatus string  `json:"review_status"`
	Changelog    *string `json:"changelog"`
	// ManifestToml is the raw odin.toml published with this version.
	ManifestToml *string `json:"manifest_toml"`
}

type catalogResponse struct {
	Data []backendAgent `json:"data"`
}

type packageDetailResponse struct {
	Agent   backendAgent        `json:"agent"`
	Version backendAgentVersion `json:"version"`
}

type cliErrorResponse struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

// --- local registry helpers ---

func getRegistryPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".odin", "registry.json")
}

// LoadRegistry reads ~/.odin/registry.json; returns an empty registry if missing.
func LoadRegistry() Registry {
	path := getRegistryPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return Registry{Agents: make(map[string]Agent)}
	}
	var reg Registry
	_ = json.Unmarshal(data, &reg) // fichier corrompu = registry vide
	if reg.Agents == nil {
		reg.Agents = make(map[string]Agent)
	}
	return reg
}

// SaveRegistry writes the registry to disk.
func SaveRegistry(reg Registry) error {
	path := getRegistryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// --- marketplace API calls ---

func doGet(path string) ([]byte, int, error) {
	base := registryURL()
	resp, err := http.Get(base + path)
	if err != nil {
		return nil, 0, fmt.Errorf("registry injoignable (%s) : le backend marketplace est-il lancé ? "+
			"Changez d'adresse avec ODIN_REGISTRY_URL", base)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read error: %w", err)
	}
	return body, resp.StatusCode, nil
}

// apiError builds a readable error from a non-2xx registry response, falling
// back to the HTTP status when the body is not a CLIErrorResponse.
func apiError(body []byte, status int) error {
	var apiErr cliErrorResponse
	if json.Unmarshal(body, &apiErr) != nil || apiErr.Code == "" {
		return fmt.Errorf("registry error: HTTP %d", status)
	}
	return fmt.Errorf("registry error (%s): %s", apiErr.Code, apiErr.Message)
}

// SearchPackages calls GET /api/v1/packages/search?q=<query> and returns
// matching agents. Without a query it lists the whole catalog
// (GET /api/v1/catalog/agents): the search route returns nothing then.
func SearchPackages(query string) ([]Agent, error) {
	path := "/api/v1/catalog/agents"
	if query != "" {
		path = "/api/v1/packages/search?q=" + url.QueryEscape(query)
	}

	body, status, err := doGet(path)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiError(body, status)
	}

	var resp catalogResponse // packages/search also returns {"data": [...]}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid registry response: %w", err)
	}

	agents := make([]Agent, len(resp.Data))
	for i, a := range resp.Data {
		agents[i] = backendAgentToLocal(a, "")
		if a.Version != nil {
			agents[i].LatestVersion = *a.Version
		}
	}
	return agents, nil
}

// FetchPackage calls GET /api/v1/packages/{name}/{version} and returns the agent ready to install.
// Pass "latest" as version to get the latest stable release.
func FetchPackage(name, version string) (Agent, error) {
	path := fmt.Sprintf("/api/v1/packages/%s/%s", url.PathEscape(name), url.PathEscape(version))

	body, status, err := doGet(path)
	if err != nil {
		return Agent{}, err
	}

	if status == http.StatusNotFound {
		var apiErr cliErrorResponse
		_ = json.Unmarshal(body, &apiErr) // corps non JSON = code vide, géré par le switch
		switch apiErr.Code {
		case "PACKAGE_NOT_FOUND":
			return Agent{}, fmt.Errorf("agent '%s' introuvable dans le registry", name)
		case "VERSION_NOT_FOUND":
			return Agent{}, fmt.Errorf("version '%s' introuvable pour l'agent '%s'", version, name)
		}
		return Agent{}, fmt.Errorf("agent '%s@%s' introuvable", name, version)
	}

	if status != http.StatusOK {
		return Agent{}, apiError(body, status)
	}

	var detail packageDetailResponse
	if err := json.Unmarshal(body, &detail); err != nil {
		return Agent{}, fmt.Errorf("invalid registry response: %w", err)
	}

	v := detail.Version
	agent := backendAgentToLocal(detail.Agent, v.Version)
	agent.ReviewStatus = v.ReviewStatus
	if v.RepoLink != nil {
		agent.Repo = ParseGitHubRepo(*v.RepoLink)
		agent.Source = versionSource(*v.RepoLink, v.Sha256, v.Subdir)
	}

	// The manifest published with the version; the one shipped in the
	// downloaded code overrides it at install (WithLocalManifest).
	if v.ManifestToml != nil && strings.TrimSpace(*v.ManifestToml) != "" {
		manifest, err := ParseManifest(*v.ManifestToml)
		if err != nil {
			return Agent{}, err
		}
		agent.Run = manifest.Run
		agent.Requires = manifest.Requires
		agent.LLM = manifest.LLM
		agent.Language = manifest.Language
		agent.Permissions = manifest.Permissions
	}

	return agent, nil
}

// versionSource turns a published repo link into a download source. Links
// published with POST /packages/publish point to the archive of a commit,
// checked against its sha256; older plain repository links fall back to
// the default branch, which nothing pins.
func versionSource(link, sha string, subdir *string) *AgentSource {
	src := &AgentSource{}
	if subdir != nil {
		src.Subdir = *subdir
	}
	link = strings.TrimSpace(link)
	if strings.HasPrefix(link, "https://") && strings.HasSuffix(link, ".tar.gz") {
		src.URL, src.Sha256 = link, sha
		return src
	}
	repo := ParseGitHubRepo(link)
	if repo == "" {
		return nil
	}
	src.URL = GitHubArchiveURL(repo)
	return src
}

// ParseRepoSpec reads the --repo flag: "owner/repo" or "owner/repo/sub/dir"
// (an agent inside a monorepo). A full GitHub URL is accepted as well.
func ParseRepoSpec(spec string) (ownerRepo, subdir string, err error) {
	s := strings.TrimSpace(spec)
	for _, prefix := range []string{"https://", "http://"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "www."), "github.com/")
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" || strings.Contains(parts[0], ".") {
		return "", "", fmt.Errorf("--repo attend owner/repo ou owner/repo/sous-dossier, reçu %q", spec)
	}
	// GitHub UI links: owner/repo/tree/<branch>/<path>
	rest := parts[2:]
	if len(rest) >= 2 && rest[0] == "tree" {
		rest = rest[2:]
	}
	subdir, err = CleanSubdir(strings.Join(rest, "/"))
	if err != nil {
		return "", "", err
	}
	return parts[0] + "/" + strings.TrimSuffix(parts[1], ".git"), subdir, nil
}

// ParseManifest decodes an odin.toml manifest.
func ParseManifest(raw string) (Agent, error) {
	var agent Agent
	if _, err := toml.Decode(raw, &agent); err != nil {
		return Agent{}, fmt.Errorf("manifest odin.toml invalide : %w", err)
	}
	return agent, nil
}

// LocalManifest parses the odin.toml (or manifest.toml) shipped in an
// installed agent's directory.
func LocalManifest(agentDir string) (Agent, error) {
	for _, filename := range []string{"odin.toml", "manifest.toml"} {
		data, err := os.ReadFile(filepath.Join(agentDir, filename))
		if err != nil {
			continue
		}
		return ParseManifest(string(data))
	}
	return Agent{}, fmt.Errorf("aucun odin.toml ou manifest.toml dans %s", agentDir)
}

// WithLocalManifest overlays the manifest shipped in agentDir on agent: the
// files that run are the ones it describes (entrypoint, permissions...).
func WithLocalManifest(agent Agent, agentDir string) Agent {
	m, err := LocalManifest(agentDir)
	if err != nil {
		return agent
	}
	if m.Run != "" {
		agent.Run = m.Run
	}
	if m.Version != "" {
		agent.Version = m.Version
	}
	agent.Requires = m.Requires
	agent.LLM = m.LLM
	agent.Language = m.Language
	agent.Permissions = m.Permissions
	return agent
}

// ParseGitHubRepo extracts "owner/repo" from a GitHub link. It accepts
// "owner/repo", "https://github.com/owner/repo(.git)" and
// "git@github.com:owner/repo.git". Returns "" if the link is not recognised.
func ParseGitHubRepo(link string) string {
	s := strings.TrimSpace(link)
	for _, prefix := range []string{"https://", "http://", "git@"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimPrefix(s, "www.")
	if rest, ok := strings.CutPrefix(s, "github.com"); ok {
		s = strings.TrimLeft(rest, ":/")
	} else if strings.Contains(s, ".") && strings.Contains(strings.SplitN(s, "/", 2)[0], ".") {
		return "" // another host
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")

	parts := strings.Split(s, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
}

func backendAgentToLocal(a backendAgent, version string) Agent {
	desc := ""
	if a.Description != nil {
		desc = *a.Description
	}
	return Agent{
		ID:          a.ID.String(),
		Name:        a.Name,
		Version:     version,
		Description: desc,
		Category:    a.Category,
		AgentType:   a.AgentType,
		Runtime:     a.Runtime,

		IsOfficialPick: a.IsOfficialPick,
		DownloadsCount: a.DownloadsCount,
	}
}
