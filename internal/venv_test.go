package internal

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInstallPythonDeps(t *testing.T) {
	if _, err := systemPython(); err != nil {
		t.Skip("python not available")
	}
	dir := t.TempDir()
	// Empty requirements: exercises venv creation + pip without network.
	req := filepath.Join(dir, "requirements.txt")
	if err := os.WriteFile(req, []byte("# none\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if HasVenv(dir) {
		t.Fatal("no venv expected before install")
	}
	if err := InstallPythonDeps(dir, req); err != nil {
		t.Fatal(err)
	}
	if !HasVenv(dir) {
		t.Fatal("venv not created")
	}
	// Second run reuses the venv.
	if err := InstallPythonDeps(dir, req); err != nil {
		t.Fatal(err)
	}
}

func TestInstallPythonDeps_ReportsPipErrors(t *testing.T) {
	if _, err := systemPython(); err != nil {
		t.Skip("python not available")
	}
	dir := t.TempDir()
	req := filepath.Join(dir, "requirements.txt")
	if err := os.WriteFile(req, []byte("not a valid requirement ===\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InstallPythonDeps(dir, req); err == nil {
		t.Fatal("pip failure must be reported, not swallowed")
	}
}

func TestSystemPython_Missing(t *testing.T) {
	prev := lookPath
	t.Cleanup(func() { lookPath = prev })
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if _, err := systemPython(); err == nil {
		t.Fatal("expected an error when no python is on PATH")
	}
}

func TestVenvBin(t *testing.T) {
	want := filepath.Join("x", ".venv", "bin")
	if runtime.GOOS == "windows" {
		want = filepath.Join("x", ".venv", "Scripts")
	}
	if got := VenvBin(VenvDir("x")); got != want {
		t.Errorf("VenvBin = %q, want %q", got, want)
	}
}
