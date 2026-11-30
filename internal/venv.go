package internal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Python agents get their own virtualenv in <agentDir>/.venv: a system-wide
// `pip install` is refused by externally-managed Pythons (PEP 668, e.g.
// Homebrew or Debian), and isolating agents avoids dependency clashes.

// VenvDir returns the virtualenv location of an agent.
func VenvDir(agentDir string) string {
	return filepath.Join(agentDir, ".venv")
}

// VenvBin returns the directory holding the virtualenv's executables.
func VenvBin(venvDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(venvDir, "Scripts")
	}
	return filepath.Join(venvDir, "bin")
}

func venvPython(venvDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(VenvBin(venvDir), "python.exe")
	}
	return filepath.Join(VenvBin(venvDir), "python")
}

// HasVenv reports whether the agent has a usable virtualenv.
func HasVenv(agentDir string) bool {
	_, err := os.Stat(venvPython(VenvDir(agentDir)))
	return err == nil
}

// lookPath is overridable in tests.
var lookPath = exec.LookPath

// systemPython returns the first Python 3 interpreter found on PATH.
func systemPython() (string, error) {
	for _, name := range []string{"python3", "python"} {
		if p, err := lookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("python introuvable : installez Python 3 (https://www.python.org/downloads/)")
}

// InstallPythonDeps creates (or reuses) the agent's virtualenv and installs
// requirements.txt into it.
func InstallPythonDeps(agentDir, requirements string) error {
	venv := VenvDir(agentDir)
	if !HasVenv(agentDir) {
		py, err := systemPython()
		if err != nil {
			return err
		}
		if out, err := exec.Command(py, "-m", "venv", venv).CombinedOutput(); err != nil {
			return fmt.Errorf("création du venv : %w%s", err, tail(out))
		}
	}
	cmd := exec.Command(venvPython(venv), "-m", "pip", "install", "--quiet", "--disable-pip-version-check", "-r", requirements)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pip install : %w%s", err, tail(out))
	}
	return nil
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
