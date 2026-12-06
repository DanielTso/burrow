package tui

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"burrow/internal/ui"
)

type kind int

const (
	note   kind = iota // what App printed: command output, warnings, stats
	user               // a message or command the user sent
	answer             // a streamed reply
)

// entry is one item of the transcript.
type entry struct {
	kind    kind
	lines   []string // note: one per line; the last one is still being written
	text    string   // user: what was sent
	md      string   // answer: the Markdown so far
	thought string   // answer: the "▸ thought for 3s" line, if any
	waiting string   // answer: shown until the first word ("waiting for qwen3…")
	done    bool     // answer: streaming finished

	// answer: md[:split] is rendered, block by block, into blocks at width w.
	blocks []string
	split  int
	w      int

	cache  string // the entry drawn at cacheW; "" with dirty
	cacheW int
	dirty  bool
}

// transcript is the chat as the middle pane shows it. It is only touched
// by the UI loop.
type transcript struct {
	entries []*entry
	render  func(md string, width int) (string, error) // Glamour
	accent  func(string) string
	dim     func(string) string
}

// openNote is the note text goes into: the last entry if it is one. While
// a reply is still being written, notes (tool steps) go above it.
func (t *transcript) openNote() *entry {
	n := len(t.entries)
	if n > 0 && t.entries[n-1].kind == note {
		return t.entries[n-1]
	}
	if n > 0 && t.entries[n-1].kind == answer && !t.entries[n-1].done {
		if n > 1 && t.entries[n-2].kind == note {
			return t.entries[n-2]
		}
		e := &entry{kind: note, lines: []string{""}}
		t.entries = append(t.entries[:n-1], e, t.entries[n-1])
		return e
	}
	e := &entry{kind: note, lines: []string{""}}
	t.entries = append(t.entries, e)
	return e
}

// write adds what App printed for an inline terminal. \r starts the line
// over (spinners and progress bars redraw that way), colours are kept,
// cursor moves and erases are dropped, and OSC 52 clipboard requests come
// back in clips instead of being shown.
func (t *transcript) write(s string) (clips []string) {
	e := t.openNote()
	e.dirty = true
	cur := func() *string { return &e.lines[len(e.lines)-1] }
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\n':
			e.lines = append(e.lines, "")
			i++
		case c == '\r' && i+1 < len(s) && s[i+1] == '\n':
			i++ // CRLF is just a newline
		case c == '\r':
			*cur() = ""
			i++
		case c == '\t':
			*cur() += "    "
			i++
		case c == 0x1b && i+1 < len(s) && s[i+1] == '[':
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) && s[j] == 'm' {
				*cur() += s[i : j+1]
			}
			i = j + 1
		case c == 0x1b && i+1 < len(s) && s[i+1] == ']':
			body, next := osc(s[i+2:])
			if text, ok := clipboardText(body); ok {
				clips = append(clips, text)
			}
			i += 2 + next
		case c == 0x1b:
			i += 2
		case c < 0x20 || c == 0x7f:
			i++ // other control characters (bell, backspace) draw nothing
		default:
			r, n := utf8.DecodeRuneInString(s[i:])
			*cur() += string(r)
			i += n
		}
	}
	return clips
}

// osc splits an OSC sequence's body from s (what follows "ESC ]") and says
// how many bytes it used, terminator included (BEL or ESC \).
func osc(s string) (body string, used int) {
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\a':
			return s[:i], i + 1
		case s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\':
			return s[:i], i + 2
		}
	}
	return s, len(s)
}

// clipboardText decodes an OSC 52 body ("52;c;<base64>").
func clipboardText(body string) (string, bool) {
	parts := strings.SplitN(body, ";", 3)
	if len(parts) != 3 || parts[0] != "52" {
		return "", false
	}
	b, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (t *transcript) addUser(text string) {
	t.entries = append(t.entries, &entry{kind: user, text: text, dirty: true})
}

// startAnswer opens the entry a reply streams into.
func (t *transcript) startAnswer() *entry {
	e := &entry{kind: answer, dirty: true}
	t.entries = append(t.entries, e)
	return e
}

// lastAnswer is the newest answer entry, or nil.
func (t *transcript) lastAnswer() *entry {
	for i := len(t.entries) - 1; i >= 0; i-- {
		if t.entries[i].kind == answer {
			return t.entries[i]
		}
	}
	return nil
}

// view draws the whole transcript at width columns.
func (t *transcript) view(width int) string {
	var parts []string
	for _, e := range t.entries {
		if e.dirty || e.cacheW != width {
			e.cache, e.cacheW, e.dirty = t.draw(e, width), width, false
		}
		if e.cache != "" {
			parts = append(parts, e.cache)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (t *transcript) draw(e *entry, width int) string {
	switch e.kind {
	case note:
		lines := e.lines
		if n := len(lines); n > 0 && lines[n-1] == "" {
			lines = lines[:n-1]
		}
		return strings.Join(lines, "\n")
	case user:
		body := ansi.Wrap(e.text, max(width-2, 10), "")
		return t.accent("› ") + strings.ReplaceAll(body, "\n", "\n  ")
	}
	return t.drawAnswer(e, width)
}

// drawAnswer formats each finished Markdown block once (cached), and the
// unfinished one on every redraw.
func (t *transcript) drawAnswer(e *entry, width int) string {
	if e.w != width {
		e.blocks, e.split, e.w = nil, 0, width
	}
	done, rest, _ := ui.SplitBlocks(e.md[e.split:], false)
	if e.done && strings.TrimSpace(rest) != "" {
		done, rest = append(done, rest), ""
	}
	for _, b := range done {
		out, err := t.render(b, width)
		if err != nil {
			out = b
		}
		e.blocks = append(e.blocks, strings.Trim(out, "\n"))
	}
	e.split = len(e.md) - len(rest)

	var parts []string
	if e.thought != "" {
		parts = append(parts, t.dim(e.thought))
	}
	if e.md == "" && !e.done && e.waiting != "" {
		parts = append(parts, t.dim(e.waiting))
	}
	parts = append(parts, e.blocks...)
	if r := strings.TrimRight(rest, "\n"); r != "" {
		// A short unfinished paragraph is formatted on every redraw, so marks
		// like ** don't flash raw. A code block or a long one stays raw until
		// it's done: formatting it on every token would make the UI crawl.
		lead := strings.TrimLeft(r, " ")
		big := len(r) > 3000 || strings.HasPrefix(lead, "```") || strings.HasPrefix(lead, "~~~")
		out, err := "", error(nil)
		if !big {
			out, err = t.render(r, width)
		}
		if !big && err == nil {
			parts = append(parts, strings.Trim(out, "\n"))
		} else {
			parts = append(parts, ansi.Wrap(r, max(width-2, 10), ""))
		}
	}
	return strings.Join(parts, "\n\n")
}
