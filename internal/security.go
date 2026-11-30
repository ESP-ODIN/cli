package internal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Defences against a malicious agent outside its container: see SECURITY.md.

// agentNamePattern keeps agent names usable as a single directory name: no
// separator, no leading dot, so "../x" can never leave ~/.odin/agents.
var agentNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidateAgentName rejects names that are not a plain directory name.
func ValidateAgentName(name string) error {
	if !agentNamePattern.MatchString(name) {
		return fmt.Errorf("nom d'agent invalide %q : minuscules, chiffres, '.', '_' ou '-' uniquement (64 caractères max)", name)
	}
	return nil
}

// AgentDir returns the local directory of an agent, refusing any name that
// could point outside ~/.odin/agents.
func AgentDir(name string) (string, error) {
	if err := ValidateAgentName(name); err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".odin", "agents", name), nil
}

var secretNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// reservedSecrets can never be requested: they configure the user's system,
// odin, or the docker client that receives the secrets in its environment.
var reservedSecrets = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "SHELL": true, "PWD": true,
	"TMPDIR": true, "TERM": true, "SSH_AUTH_SOCK": true,
	OpenRouterKeyName: true, // the LLM key stays with odin
}

var reservedSecretPrefixes = []string{"ODIN_", "DOCKER_", "BUILDKIT_", "LD_", "DYLD_", "GIT_"}

// ValidateSecretName rejects secret names an agent may not request.
func ValidateSecretName(name string) error {
	if !secretNamePattern.MatchString(name) {
		return fmt.Errorf("nom de secret invalide %q : majuscules, chiffres et '_' uniquement", name)
	}
	if reservedSecrets[name] {
		return fmt.Errorf("secret réservé %q : un agent ne peut pas le demander", name)
	}
	for _, p := range reservedSecretPrefixes {
		if strings.HasPrefix(name, p) {
			return fmt.Errorf("secret réservé %q (préfixe %s) : un agent ne peut pas le demander", name, p)
		}
	}
	return nil
}

// ValidateManifest checks the fields of a manifest that odin uses on the
// host, outside the sandbox.
func ValidateManifest(agent Agent) error {
	if err := ValidateAgentName(agent.Name); err != nil {
		return err
	}
	for _, k := range agent.Requires {
		if err := ValidateSecretName(k); err != nil {
			return err
		}
	}
	return nil
}

// sensitiveHomeDirs are never mounted into a sandbox, nor anything inside.
var sensitiveHomeDirs = []string{
	".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", ".config",
	".odin", ".orbstack", ".netrc", "Library",
}

// CheckWorkdir refuses to mount a directory that would hand the agent more
// than a project: the filesystem root, the home directory or one of its
// parents, or a directory holding credentials.
func CheckWorkdir(dir string) error {
	dir = realPath(dir)
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fmt.Errorf("dossier personnel introuvable")
	}
	home = realPath(home)

	if dir == filepath.VolumeName(dir)+string(filepath.Separator) {
		return fmt.Errorf("refus de donner accès à la racine du disque")
	}
	if dir == home || isInside(home, dir) {
		return fmt.Errorf("refus de donner accès à %s : il contient votre dossier personnel (clés SSH, secrets odin…)", dir)
	}
	for _, d := range sensitiveHomeDirs {
		p := filepath.Join(home, d)
		if dir == p || isInside(dir, p) {
			return fmt.Errorf("refus de donner accès à %s : dossier sensible", dir)
		}
	}
	return nil
}

// ProtectedPaths lists what stays read-only even when the agent may write
// the directory: git metadata and hooks run later by the user's own git,
// outside the sandbox.
func ProtectedPaths(dir string) []string {
	var paths []string
	gitPath := filepath.Join(dir, ".git")
	if _, err := os.Lstat(gitPath); err == nil {
		paths = append(paths, gitPath)
	}
	// A repo may run hooks from a tracked directory (core.hooksPath, e.g.
	// .husky): writable, it would run the agent's code at the next commit.
	out, err := exec.Command("git", "-C", dir, "config", "--get", "core.hooksPath").Output()
	if err == nil {
		hooks := strings.TrimSpace(string(out))
		if hooks != "" {
			if !filepath.IsAbs(hooks) {
				hooks = filepath.Join(dir, hooks)
			}
			if isInside(hooks, dir) {
				if _, err := os.Stat(hooks); err == nil {
					paths = append(paths, hooks)
				}
			}
		}
	}
	return paths
}

// isInside reports whether path is strictly inside dir.
func isInside(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func realPath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
