package repl

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/ergochat/readline"
)

// ghostText is the hint drawn dim after the cursor while a command name is
// typed: the rest of the name Enter would run plus its help, or the
// candidates when the prefix is ambiguous. It is "" once the line has a
// space, the cursor isn't at the end, or nothing fits in room columns.
func ghostText(line []rune, pos, room int) string {
	s := string(line)
	if pos != len(line) || len(s) < 2 || s[0] != '/' || strings.ContainsAny(s, " \t") {
		return ""
	}
	name := s[1:]
	cmd, ok, cands := resolveCommand(name)
	var rest, full string
	switch {
	case ok:
		rest = cmd.Name[len(name):]
		full = rest + "  " + cmd.Help
	case len(cands) > 0:
		names := make([]string, len(cands))
		for i, c := range cands {
			names[i] = c.Name
		}
		full = "  " + strings.Join(names, " · ")
	}
	switch {
	case utf8.RuneCountInString(full) <= room:
		return full
	case utf8.RuneCountInString(rest) <= room:
		return rest
	}
	return ""
}

// promptWidth is the width of "› " and "… ".
const promptWidth = 2

// ghostPainter draws ghostText after the line and moves the cursor back over
// it, so the line itself is untouched. Every paint starts by clearing to the
// end of the line: readline's fast path for typing at the end paints only the
// new runes, and on Enter that clear is what removes the hint.
func (a *App) ghostPainter(line []rune, pos int) []rune {
	out := append([]rune("\x1b[0K"), line...)
	g := ghostText(line, pos, a.Term.Width()-promptWidth-len(line)-1)
	if g == "" {
		return out
	}
	return append(out, []rune(fmt.Sprintf("\x1b[2m%s\x1b[0m\x1b[%dD", g, utf8.RuneCountInString(g)))...)
}

// ghostListener redraws the whole line while a hint is shown or was just
// shown (the fast path can't), and accepts the hinted name on Right arrow at
// the end of the line.
func ghostListener() readline.Listener {
	shown := false
	return func(line []rune, pos int, key rune) ([]rune, int, bool) {
		g := ghostText(line, pos, math.MaxInt)
		if key == readline.CharForward {
			if rest, _, _ := strings.Cut(g, "  "); rest != "" {
				line = append(line, []rune(rest)...)
				shown = true
				return line, len(line), true
			}
		}
		redraw := g != "" || shown
		shown = g != ""
		return line, pos, redraw
	}
}
