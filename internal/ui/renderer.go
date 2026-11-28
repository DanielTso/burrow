package ui

import (
	"fmt"
	"io"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
)

// StreamRenderer prints a streamed Markdown answer inline. In rich mode
// each block is shown raw while it's being written, then redrawn in place,
// formatted, as soon as it's complete. A block too tall to redraw (it has
// scrolled off screen) is left raw, so nothing is ever printed twice.
type StreamRenderer struct {
	t       Term
	render  func(string) (string, error)
	pending string // raw text of the unfinished block
	shown   string // raw text currently on screen that may still be redrawn
	last    byte   // last byte written, for Close's trailing newline
}

func NewStreamRenderer(t Term, render func(md string) (string, error)) *StreamRenderer {
	return &StreamRenderer{t: t, render: render}
}

func (r *StreamRenderer) out(s string) {
	if s == "" {
		return
	}
	io.WriteString(r.t.Out, s)
	r.last = s[len(s)-1]
}

func (r *StreamRenderer) Write(s string) {
	if !r.t.Rich {
		r.out(s)
		return
	}
	r.out(s)
	r.shown += s
	r.pending += s
	done, rest, _ := SplitBlocks(r.pending, false)
	if len(done) == 0 {
		return
	}
	r.pending = rest
	r.redraw(done, rest)
}

// redraw replaces everything in r.shown with the formatted blocks followed
// by the still-raw rest. If it can't (too tall, or rendering failed), the
// raw text stays.
func (r *StreamRenderer) redraw(blocks []string, rest string) {
	up := upRows(r.shown, r.width())
	if up >= r.t.Height()-2 {
		r.shown = rest
		return
	}
	var formatted strings.Builder
	for _, b := range blocks {
		out, err := r.render(b)
		if err != nil {
			r.shown = rest
			return
		}
		formatted.WriteString(strings.Trim(out, "\n"))
		formatted.WriteString("\n\n")
	}
	r.out("\r")
	if up > 0 {
		r.out(fmt.Sprintf("\x1b[%dA", up))
	}
	r.out("\x1b[J")
	r.out(formatted.String())
	r.out(rest)
	r.shown = rest
}

// Close flushes the unfinished block (even an unclosed code fence).
func (r *StreamRenderer) Close() {
	if r.t.Rich && strings.TrimSpace(r.pending) != "" {
		p := r.pending
		r.pending = ""
		r.redraw([]string{p}, "")
	}
	if r.last != 0 && r.last != '\n' {
		r.out("\n")
	}
}

func (r *StreamRenderer) width() int {
	if r.t.Width == nil {
		return 80
	}
	if w := r.t.Width(); w > 0 {
		return w
	}
	return 80
}

// upRows is how many rows the cursor moved down while s was printed,
// counting soft wraps at width w.
func upRows(s string, w int) int {
	lines := strings.Split(s, "\n")
	n := 0
	for _, l := range lines[:len(lines)-1] {
		cols := lipgloss.Width(l)
		rows := (cols + w - 1) / w
		if rows < 1 {
			rows = 1
		}
		n += rows
	}
	n += lipgloss.Width(lines[len(lines)-1]) / w
	return n
}

// GlamourRenderer formats Markdown for the terminal. style is "dark" or "light".
func GlamourRenderer(style string, width func() int) func(string) (string, error) {
	cache := map[int]*glamour.TermRenderer{}
	return func(md string) (string, error) {
		w := width()
		if w <= 0 {
			w = 80
		}
		if w > 120 {
			w = 120
		}
		tr, ok := cache[w]
		if !ok {
			var err error
			tr, err = glamour.NewTermRenderer(glamour.WithStandardStyle(style), glamour.WithWordWrap(w-4))
			if err != nil {
				return "", err
			}
			cache[w] = tr
		}
		return tr.Render(md)
	}
}
