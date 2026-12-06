// Package tui is burrow's full-screen front end (--tui). It drives the same
// repl.App as the inline chat: commands, pickers and /code run the same
// code, with output and pickers shown in panes instead of inline.
package tui

import (
	"context"
	"fmt"
	"io"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"burrow/internal/repl"
	"burrow/internal/ui"
)

// Run takes over the screen until the user quits. start is the startup
// step (pick a model, start the chat); it runs inside the TUI so its
// picker and warnings show there. A start error ends the TUI and is
// returned.
func Run(a *repl.App, start func(context.Context) error, out io.Writer) error {
	jobs := make(chan job, 16)
	width := &atomic.Int64{}
	width.Store(80)
	m := newModel(a, jobs, width)
	p := tea.NewProgram(m)
	m.send = p.Send

	a.Term = ui.Term{
		Out:    sendWriter(p.Send),
		Rich:   true,
		Width:  func() int { return int(width.Load()) },
		Height: func() int { return 24 }, // only the inline renderer uses it
		Style:  a.Term.Style,
	}
	a.Err = nil
	w := &worker{a: a, send: p.Send, start: start}
	a.Pickers = pickers{p.Send}
	a.Exec = w.exec
	a.PullInBackground = func(ref string) { p.Send(bgPullMsg(ref)) }
	a.TurnHook = w.turn // /web's answer streams like any other

	jobs <- job{kind: jobStart}
	m.pending = 1
	go w.loop(jobs)
	_, err := p.Run()
	if t := m.tail(); t != "" {
		fmt.Fprintln(out, t)
	}
	if err != nil {
		return err
	}
	return m.fatal
}

// sendWriter hands what App prints to the UI loop.
type sendWriter func(tea.Msg)

func (s sendWriter) Write(b []byte) (int, error) {
	s(outMsg(string(b)))
	return len(b), nil
}

var _ io.Writer = sendWriter(nil)
