// Package ui is burrow's inline terminal look: colors, formatted Markdown,
// spinners, progress bars and pickers. It never takes over the full screen.
package ui

import (
	"io"
	"os"

	"charm.land/lipgloss/v2"
	"golang.org/x/term"
)

// Term describes where output goes and what it can do.
type Term struct {
	Out           io.Writer
	Rich          bool // colors, formatting, spinners, cursor movement
	Width, Height func() int
	Style         string // glamour style: "dark" or "light"
}

// Detect inspects out. Rich needs a TTY, no NO_COLOR, and render != plain.
func Detect(out *os.File, renderPlain bool) Term {
	fd := int(out.Fd())
	isTTY := term.IsTerminal(fd)
	t := Term{
		Out:  out,
		Rich: isTTY && os.Getenv("NO_COLOR") == "" && !renderPlain,
		Width: func() int {
			w, _, err := term.GetSize(fd)
			if err != nil {
				return 80
			}
			return w
		},
		Height: func() int {
			_, h, err := term.GetSize(fd)
			if err != nil {
				return 24
			}
			return h
		},
		Style: "dark",
	}
	if s := os.Getenv("GLAMOUR_STYLE"); s == "light" || s == "dark" {
		t.Style = s
	} else if t.Rich && !lipgloss.HasDarkBackground(os.Stdin, out) {
		t.Style = "light"
	}
	return t
}

var (
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	accent = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Bold(true)
	good   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	bad    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

func (t Term) paint(s lipgloss.Style, text string) string {
	if !t.Rich {
		return text
	}
	return s.Render(text)
}

// Dim, Accent, OK and Err style one line of text (plain when not rich).
func (t Term) Dim(s string) string    { return t.paint(dim, s) }
func (t Term) Accent(s string) string { return t.paint(accent, s) }
func (t Term) OK(s string) string     { return t.paint(good, "✓ "+s) }
func (t Term) Err(s string) string    { return t.paint(bad, "✗ "+s) }
