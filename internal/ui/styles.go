// Package ui is burrow's inline terminal look: colors, formatted Markdown,
// spinners, progress bars and pickers. It never takes over the full screen.
package ui

import (
	"io"
	"os"
	"strings"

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
	t.Style = styleFromEnv(os.Getenv)
	return t
}

// styleFromEnv picks the Markdown theme without querying the terminal
// (a query can stall for seconds and swallow type-ahead): GLAMOUR_STYLE
// wins, then COLORFGBG ("fg;bg", bg 7 or 15 = light), else dark.
func styleFromEnv(getenv func(string) string) string {
	if s := getenv("GLAMOUR_STYLE"); s == "light" || s == "dark" {
		return s
	}
	if v := getenv("COLORFGBG"); v != "" {
		parts := strings.Split(v, ";")
		if bg := parts[len(parts)-1]; bg == "7" || bg == "15" {
			return "light"
		}
	}
	return "dark"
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

// Dim, Accent, OK, Err and Warn style one line of text (plain when not rich).
// Warn is Err's red without the cross, for a note that isn't a failure.
func (t Term) Dim(s string) string    { return t.paint(dim, s) }
func (t Term) Accent(s string) string { return t.paint(accent, s) }
func (t Term) OK(s string) string     { return t.paint(good, "✓ "+s) }
func (t Term) Err(s string) string    { return t.paint(bad, "✗ "+s) }
func (t Term) Warn(s string) string   { return t.paint(bad, s) }

// Added and Removed colour diff lines (plain when not rich).
// Tabs are kept, so changed lines line up with the context lines.
func (t Term) Added(s string) string   { return t.paint(good.TabWidth(lipgloss.NoTabConversion), s) }
func (t Term) Removed(s string) string { return t.paint(bad.TabWidth(lipgloss.NoTabConversion), s) }
