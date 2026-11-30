package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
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
	width := 0
	for _, r := range rows {
		width = max(width, lipgloss.Width(r.Label))
	}
	lines := []string{title, ""}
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
	fmt.Println(style.Render(strings.Join(lines, "\n")))
}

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
