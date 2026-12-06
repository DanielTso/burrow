package ui

import (
	"bytes"
	"strings"

	"github.com/alecthomas/chroma/v2/quick"
	"github.com/charmbracelet/x/ansi"
)

// renderCode draws a fenced code block in a frame labelled with its
// language, coloured, every line kept (long ones wrap inside the frame).
// ok is false when block isn't a fenced code block.
func renderCode(block string, width int, style string) (string, bool) {
	lines := strings.Split(strings.TrimRight(block, "\n"), "\n")
	open := fenceMark(lines[0])
	if open == "" {
		return "", false
	}
	info := strings.Fields(strings.TrimLeft(strings.TrimSpace(lines[0]), "`~"))
	lang := ""
	if len(info) > 0 {
		lang = info[0]
	}
	body := lines[1:]
	if n := len(body); n > 0 {
		if m := fenceMark(body[n-1]); m != "" && m[0] == open[0] && len(m) >= len(open) {
			body = body[:n-1]
		}
	}
	code := strings.ReplaceAll(strings.Join(body, "\n"), "\t", "    ")
	theme := "monokai"
	if style == "light" {
		theme = "github"
	}
	var buf bytes.Buffer
	if err := quick.Highlight(&buf, code, lang, "terminal256", theme); err != nil {
		buf.Reset()
		buf.WriteString(code)
	}

	avail := max(min(width, 120)-4, 20) // Glamour's margins, so code lines up with text
	label := "─"
	if lang != "" {
		label = "─ " + lang + " "
	}
	var b strings.Builder
	b.WriteString("  " + dim.Render("╭"+label+strings.Repeat("─", max(avail-1-ansi.StringWidth(label), 0))) + "\n")
	bar := "  " + dim.Render("│") + " "
	for _, l := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		for _, part := range strings.Split(ansi.Hardwrap(l, avail-2, true), "\n") {
			b.WriteString(bar + part + "\x1b[0m\n")
		}
	}
	b.WriteString("  " + dim.Render("╰"+strings.Repeat("─", avail-1)))
	return b.String(), true
}
