package ui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
)

// Building blocks for `odin run` / `odin install`: a checklist of the
// preparation steps, a summary of the sandbox, and a frame around the agent's
// own output, so the user sees what happens on their machine.

const checkLabelWidth = 10

// Check prints a completed step: "  ✓ Label      detail".
func Check(label, detail string) {
	fmt.Printf("  %s %s %s\n",
		StyleSuccess.Render("✓"),
		StyleHeader.Render(pad(label, checkLabelWidth)),
		StyleMuted.Render(detail))
}

// Fail prints a failed step followed by its hints.
func Fail(label, msg string, hints ...string) {
	fmt.Printf("  %s %s %s\n",
		StyleError.Render("✗"),
		StyleHeader.Render(pad(label, checkLabelWidth)),
		StyleError.Render(msg))
	for _, h := range hints {
		fmt.Println(StyleMuted.Render("    " + h))
	}
	Blank()
}

// Title prints the header of a command: "  ᚩ odin run · name version".
func Title(action, name, version string) {
	Blank()
	line := StyleAccent.Render("ᚩ odin "+action) + StyleMuted.Render(" · ") + StyleName.Render(name)
	if version != "" {
		line += " " + StyleVersion.Render(version)
	}
	fmt.Println("  " + line)
	Blank()
}

// Row is one line of a Box: a label and its lines of value. A value starting
// with "!" is highlighted as a caveat.
type Row struct {
	Label  string
	Values []string
}

var (
	boxBorder = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorOrange).
			Padding(0, 1).
			MarginLeft(2)
	boxBorderDanger = boxBorder.BorderForeground(colorRed)
)

// SandboxBox prints the frame describing what the agent can and cannot do.
func SandboxBox(title string, rows []Row) {
	printBox(boxBorder, StyleAccent.Render("🛡  "+title), rows)
}

// DangerBox prints a red frame, used when the sandbox is bypassed.
func DangerBox(title string, rows []Row) {
	printBox(boxBorderDanger, StyleError.Render("⚠  "+title), rows)
}

func printBox(style lipgloss.Style, title string, rows []Row) {
	lines := append([]string{title, ""}, rowLines(rows)...)
	fmt.Println(style.Render(strings.Join(lines, "\n")))
}

// rowLines renders rows as aligned "label  value" lines.
func rowLines(rows []Row) []string {
	width := 0
	for _, r := range rows {
		width = max(width, lipgloss.Width(r.Label))
	}
	var lines []string
	for _, r := range rows {
		for i, v := range r.Values {
			label := ""
			if i == 0 {
				label = r.Label
			}
			value := StyleDesc.Render(v)
			if rest, ok := strings.CutPrefix(v, "!"); ok {
				value = StyleAccent.Render(rest)
			}
			lines = append(lines, StyleMuted.Render(pad(label, width))+"  "+value)
		}
	}
	return lines
}

// TermWidth returns the terminal's width, or 0 when stdout is not one.
func TermWidth() int {
	w, _, err := term.GetSize(os.Stdout.Fd())
	if err != nil {
		return 0
	}
	return w
}

// SandboxFrame is a frame open on the right, drawn around an agent run:
// the sandbox description, then everything the agent prints, then the end
// of the session. What is inside the frame happened inside the container.
type SandboxFrame struct {
	out   io.Writer
	width int

	mu sync.Mutex
	// prefixed is whether the cursor is past the frame's bar on the current
	// line; drawn is whether the line got one before a carriage return.
	prefixed, drawn bool
	// written is whether the agent printed anything in the frame.
	written bool
}

var frameStyle = lipgloss.NewStyle().Foreground(colorOrange)

// OpenSandbox prints the top of the frame and the sandbox description.
func OpenSandbox(title string, rows []Row) *SandboxFrame {
	f := &SandboxFrame{out: os.Stdout, width: 60}
	if w := TermWidth(); w > 0 {
		f.width = min(72, max(40, w-4))
	}
	f.println(f.rule("╭", StyleAccent.Render("🛡  "+title)))
	for _, l := range rowLines(rows) {
		f.println(f.bar() + l)
	}
	return f
}

// Section prints a labelled separator inside the frame.
func (f *SandboxFrame) Section(label string) {
	f.println(f.bar())
	f.println(f.rule("├", label))
}

// Write prints the agent's output inside the frame: every line, including
// the ones redrawn after a carriage return (progress bars), starts with the
// frame's bar.
func (f *SandboxFrame) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written = f.written || len(p) > 0
	bar := []byte(f.bar())
	var buf bytes.Buffer
	for _, b := range p {
		switch b {
		case '\n':
			if !f.prefixed && !f.drawn {
				buf.Write(bar) // empty line
			}
			buf.WriteByte(b)
			f.prefixed, f.drawn = false, false
		case '\r':
			buf.WriteByte(b)
			f.drawn = f.drawn || f.prefixed
			f.prefixed = false
		default:
			if !f.prefixed {
				buf.Write(bar)
				f.prefixed = true
			}
			buf.WriteByte(b)
		}
	}
	if _, err := f.out.Write(buf.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Empty reports whether nothing was written in the frame yet.
func (f *SandboxFrame) Empty() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.written
}

// Note prints a muted line inside the frame.
func (f *SandboxFrame) Note(s string) { f.println(f.bar() + StyleMuted.Render(s)) }

// Close ends the frame: a last section describing how the session ended,
// then the closing corner with the run's result.
func (f *SandboxFrame) Close(title string, lines []string, ok bool, result string) {
	f.mu.Lock()
	if f.prefixed {
		// The agent's last line had no newline.
		_, _ = io.WriteString(f.out, "\n")
		f.prefixed = false
	}
	f.mu.Unlock()
	f.Section(title)
	for _, l := range lines {
		f.println(f.bar() + StyleMuted.Render(l))
	}
	mark := StyleSuccess.Render("✓ ") + StyleHeader.Render(result)
	if !ok {
		mark = StyleError.Render("✗ " + result)
	}
	f.println("  " + frameStyle.Render("╰─ ") + mark)
}

func (f *SandboxFrame) bar() string { return "  " + frameStyle.Render("│") + " " }

// rule draws "corner─ label ─────" across the frame's width.
func (f *SandboxFrame) rule(corner, label string) string {
	fill := max(2, f.width-3-lipgloss.Width(label))
	return "  " + frameStyle.Render(corner+"─ ") + label + " " + frameStyle.Render(strings.Repeat("─", fill))
}

func (f *SandboxFrame) println(s string) { _, _ = fmt.Fprintln(f.out, s) }

// OutputStart and OutputEnd frame the agent's own output.
func OutputStart(label string) {
	Blank()
	fmt.Println(StyleDivider.Render("  ── ") + StyleMuted.Render(label) + StyleDivider.Render(" "+strings.Repeat("─", max(0, 44-lipgloss.Width(label)))))
}

func OutputEnd() {
	fmt.Println(StyleDivider.Render("  " + strings.Repeat("─", 48)))
}

func pad(s string, width int) string {
	if w := lipgloss.Width(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}
