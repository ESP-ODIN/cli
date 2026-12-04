package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSandboxFrame_WriteKeepsOutputInsideFrame(t *testing.T) {
	var out bytes.Buffer
	f := &SandboxFrame{out: &out, width: 40}
	// Split writes, an empty line, CRLF from a TTY and a progress bar
	// redrawn with \r: every terminal line must start with the bar.
	for _, chunk := range []string{"hel", "lo\n\nfrom tty\r\n", "\r\n", "10%\r50%\r100%\n", "no newline"} {
		if _, err := f.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	f.Close("fin", []string{"détail"}, true, "Terminé")

	got := ansi.Strip(out.String())
	for _, want := range []string{
		"  │ hello\n", "  │ \n", "  │ from tty\r\n\r  │ \n",
		"  │ 10%\r  │ 50%\r  │ 100%\n", "  │ no newline\n",
		"  ├─ fin ", "  │ détail\n", "  ╰─ ✓ Terminé\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

func TestSandboxFrame_Empty(t *testing.T) {
	f := &SandboxFrame{out: &bytes.Buffer{}, width: 40}
	if !f.Empty() {
		t.Fatal("new frame not empty")
	}
	_, _ = f.Write([]byte("x"))
	if f.Empty() {
		t.Error("frame with output reported empty")
	}
}

func TestSandboxFrame_CloseReportsFailure(t *testing.T) {
	var out bytes.Buffer
	f := &SandboxFrame{out: &out, width: 40}
	f.Close("fin", nil, false, "code 2")
	if got := ansi.Strip(out.String()); !strings.Contains(got, "╰─ ✗ code 2") {
		t.Errorf("got %q", got)
	}
}
