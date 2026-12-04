package internal

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Every agent runs in a container built by odin from an official base image:
// the agent's own Dockerfile, if any, is ignored so the sandbox is always the
// one odin controls.

// DockerHost is how a container reaches services running on the user's
// machine (e.g. Ollama on localhost:11434).
const DockerHost = "host.docker.internal"

// AgentMount is where the agent's code lives inside the container.
const AgentMount = "/agent"

// Container limits applied to every agent.
const (
	SandboxMemory = "2g"
	SandboxCPUs   = "2"
	SandboxPids   = "256"
)

// dockerCommand is overridable in tests.
var dockerCommand = "docker"

// DockerAvailable returns the daemon version, or an error when the docker
// CLI is missing or its daemon does not answer.
func DockerAvailable() (string, error) {
	if _, err := exec.LookPath(dockerCommand); err != nil {
		return "", fmt.Errorf("docker n'est pas installé")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, dockerCommand, "version", "--format", "{{.Server.Version}}").Output()
	if err != nil {
		return "", fmt.Errorf("le démon Docker ne répond pas")
	}
	return strings.TrimSpace(string(out)), nil
}

// --- image ---

type langImage struct {
	base     string
	depsFile string // copied and installed before the code, for layer caching
	install  string
}

var languages = map[string]langImage{
	"python": {"python:3.12-slim", "requirements.txt", "pip install --no-cache-dir --disable-pip-version-check -r requirements.txt"},
	"node":   {"node:22-slim", "package.json", "npm install --omit=dev --no-audit --no-fund"},
}

// AgentLanguage returns the agent's language: the manifest's `language`, or a
// guess from the files it ships.
func AgentLanguage(agent Agent, agentDir string) (string, error) {
	lang := strings.ToLower(strings.TrimSpace(agent.Language))
	if lang == "" {
		for _, name := range []string{"python", "node"} {
			if fileExists(filepath.Join(agentDir, languages[name].depsFile)) {
				lang = name
				break
			}
		}
	}
	if lang == "" {
		return "", fmt.Errorf("langage de l'agent inconnu : déclarez `language` dans son manifest (python ou node)")
	}
	if _, ok := languages[lang]; !ok {
		return "", fmt.Errorf("langage %q non pris en charge (python ou node)", lang)
	}
	return lang, nil
}

// skippedInContext never enters the image: VCS data, local environments and
// the agent's own Docker files.
var skippedInContext = map[string]bool{
	".git": true, ".venv": true, "venv": true, "__pycache__": true, "node_modules": true,
	".env": true, "Dockerfile": true, ".dockerignore": true,
}

// generatedDockerfile is the image recipe for an agent.
func generatedDockerfile(lang, agentDir string) string {
	l := languages[lang]
	var b strings.Builder
	fmt.Fprintf(&b, "FROM %s\n", l.base)
	// git: most agents work on the user's repository.
	b.WriteString("RUN apt-get update && apt-get install -y --no-install-recommends git && rm -rf /var/lib/apt/lists/*\n")
	b.WriteString("ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1\n")
	fmt.Fprintf(&b, "WORKDIR %s\n", AgentMount)
	if fileExists(filepath.Join(agentDir, l.depsFile)) {
		fmt.Fprintf(&b, "COPY %s ./\nRUN %s\n", l.depsFile, l.install)
	}
	fmt.Fprintf(&b, "COPY . %s\n", AgentMount)
	return b.String()
}

// BuildContext packs the agent's files and the generated Dockerfile into a
// deterministic tar, and returns it with its content hash.
func BuildContext(agentDir, lang string) ([]byte, string, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, mode int64, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Unix(0, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	if err := add("Dockerfile", 0o644, []byte(generatedDockerfile(lang, agentDir))); err != nil {
		return nil, "", err
	}
	if err := add(".dockerignore", 0o644, []byte("Dockerfile\n.dockerignore\n")); err != nil {
		return nil, "", err
	}

	err := filepath.WalkDir(agentDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == agentDir {
			return nil
		}
		if skippedInContext[d.Name()] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // directories are implied, symlinks are not followed
		}
		rel, err := filepath.Rel(agentDir, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return add(filepath.ToSlash(rel), int64(info.Mode().Perm()), data)
	})
	if err != nil {
		return nil, "", fmt.Errorf("lecture des fichiers de l'agent : %w", err)
	}
	if err := tw.Close(); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])[:12], nil
}

var imageNameInvalid = regexp.MustCompile(`[^a-z0-9._-]+`)

// ImageRepo returns the local image repository of an agent.
func ImageRepo(name string) string {
	n := strings.Trim(imageNameInvalid.ReplaceAllString(strings.ToLower(name), "-"), "-._")
	if n == "" {
		n = "agent"
	}
	return "odin-agent/" + n
}

// AgentImage is the tag of an agent build: a new content hash means new code
// or dependencies, hence a rebuild.
func AgentImage(name, hash string) string {
	return ImageRepo(name) + ":" + hash
}

// DockerImageExists reports whether image is already built locally.
func DockerImageExists(image string) bool {
	return exec.Command(dockerCommand, "image", "inspect", image).Run() == nil
}

// BuildImage builds image from a BuildContext tar and removes the agent's
// previous builds.
func BuildImage(context []byte, image string) error {
	cmd := exec.Command(dockerCommand, "build", "--quiet", "--label", "dev.odin.agent=true", "-t", image, "-")
	cmd.Stdin = bytes.NewReader(context)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker build : %w%s", err, tail(out))
	}
	repo, keep, _ := strings.Cut(image, ":")
	removeImages(repo, keep)
	return nil
}

// RemoveAgentImages deletes every local image of an agent.
func RemoveAgentImages(name string) {
	removeImages(ImageRepo(name), "")
}

func removeImages(repo, keepTag string) {
	out, err := exec.Command(dockerCommand, "image", "ls", "--format", "{{.Tag}}", repo).Output()
	if err != nil {
		return
	}
	var refs []string
	for _, tag := range strings.Fields(string(out)) {
		if tag != keepTag && tag != "<none>" {
			refs = append(refs, repo+":"+tag)
		}
	}
	if len(refs) > 0 {
		// Best-effort : une ancienne image encore utilisée par un conteneur
		// reste, sans gêner le run en cours.
		_ = exec.Command(dockerCommand, append([]string{"image", "rm", "-f"}, refs...)...).Run()
	}
}

// --- run ---

// ContainerURL rewrites a URL pointing at the user's machine so it is
// reachable from inside a container. Other URLs are returned unchanged.
func ContainerURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
	default:
		return raw
	}
	if port := u.Port(); port != "" {
		u.Host = DockerHost + ":" + port
	} else {
		u.Host = DockerHost
	}
	return u.String()
}

// SandboxSpec describes one containerised agent run.
type SandboxSpec struct {
	Image string
	// Name is the container's name, so odin can check it was removed.
	Name   string
	Policy Policy
	// HostDir is the user's current directory, mounted per Policy.Files.
	HostDir string
	// Env lists variable names forwarded from the docker process environment
	// (values never appear on the command line, so `ps` cannot leak keys).
	Env     []string
	Command []string
	TTY     bool
	// ReadOnly lists paths inside HostDir mounted read-only over it.
	ReadOnly []string
}

// SandboxArgs builds the `docker run` arguments for spec.
func SandboxArgs(spec SandboxSpec) []string {
	args := []string{"run", "--rm", "-i"}
	if spec.Name != "" {
		args = append(args, "--name", spec.Name)
	}
	if spec.TTY {
		args = append(args, "-t")
	}
	args = append(args,
		// No privilege, no way to regain one, nothing writable but /tmp.
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--tmpfs", "/tmp:rw,exec,nosuid,size=512m",
		"--memory", SandboxMemory,
		"--cpus", SandboxCPUs,
		"--pids-limit", SandboxPids,
		"-e", "HOME=/tmp",
	)
	if runtime.GOOS != "windows" {
		// Files written in the mounted directory belong to the user.
		args = append(args, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
	}

	workdir := "/tmp"
	if spec.Policy.Files != FilesNone {
		workdir = ContainerPath(spec.HostDir)
		mount := spec.HostDir + ":" + workdir
		if spec.Policy.Files == FilesRead {
			mount += ":ro"
		}
		args = append(args, "-v", mount)
		for _, p := range spec.ReadOnly {
			rel, err := filepath.Rel(spec.HostDir, p)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			args = append(args, "-v", p+":"+workdir+"/"+filepath.ToSlash(rel)+":ro")
		}
		// The mounted repo belongs to another uid than the image's user:
		// without this git refuses it ("dubious ownership").
		args = append(args,
			"-e", "GIT_CONFIG_COUNT=1",
			"-e", "GIT_CONFIG_KEY_0=safe.directory",
			"-e", "GIT_CONFIG_VALUE_0=*",
		)
	}
	args = append(args, "-w", workdir)

	if spec.Policy.Network == NetworkNone {
		args = append(args, "--network", "none")
	} else if runtime.GOOS == "linux" {
		// Docker Desktop and OrbStack provide host.docker.internal; plain
		// Docker Engine on Linux needs it mapped explicitly.
		args = append(args, "--add-host", DockerHost+":host-gateway")
	}

	for _, name := range spec.Env {
		args = append(args, "-e", name)
	}
	args = append(args, spec.Image)
	return append(args, spec.Command...)
}

// ContainerName returns a unique name for one run of an agent.
func ContainerName(agent string) string {
	n := strings.TrimPrefix(ImageRepo(agent), "odin-agent/")
	return "odin-" + n + "-" + uuid.NewString()[:8]
}

// ContainerGone reports whether the container no longer exists: `docker run
// --rm` returns once it is removed, this makes it visible to the user.
func ContainerGone(name string) bool {
	return exec.Command(dockerCommand, "container", "inspect", name).Run() != nil
}

// ContainerPath is where a host directory is mounted: the same path, so paths
// given as arguments stay valid (Windows paths go under /workspace).
func ContainerPath(hostDir string) string {
	if runtime.GOOS == "windows" {
		return "/workspace"
	}
	return hostDir
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// tail keeps the last lines of a command output for error messages.
func tail(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return "\n    " + strings.Join(lines, "\n    ")
}
