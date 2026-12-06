package tui

import (
	"context"
	"fmt"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/repl"
	"burrow/internal/ui"
)

type jobKind int

const (
	jobStart   jobKind = iota // the startup step: pick a model, start the chat
	jobText                   // a message or a slash command
	jobMenu                   // the bare-/ command list
	jobQuit                   // the end-of-chat questions, then quit
	jobRefresh                // reload the model list (after a background pull)
)

type job struct {
	kind jobKind
	text string
}

// Messages from the worker to the UI loop.
type (
	outMsg       string // App printed this
	jobStartMsg  struct{ cancel context.CancelFunc }
	jobDoneMsg   struct{ snap repl.Snapshot }
	quitMsg      struct{ err error } // leave the TUI; err is a startup failure
	turnStartMsg struct{ used int }  // a reply begins; used = context before it
	deltaMsg     dmr.Delta
	turnEndMsg   struct{}
	prefillMsg   string // put this in the input, ready to finish
	formMsg      struct {
		form *huh.Form
		done chan error
	}
	diffMsg struct {
		diff string
		done chan diffAnswer
	}
	docMsg  struct{ title, markdown string } // /view: show this document in a pane
	execMsg struct {
		cmd  *exec.Cmd
		done chan error
	}
)

type diffAnswer struct {
	ok  bool
	err error
}

// worker runs jobs one at a time, so App's state is only ever touched by
// one goroutine. Everything it shows goes to the UI loop through send.
type worker struct {
	a     *repl.App
	send  func(tea.Msg)
	start func(context.Context) error
}

func (w *worker) loop(jobs <-chan job) {
	for j := range jobs {
		ctx, cancel := context.WithCancel(context.Background())
		w.send(jobStartMsg{cancel})
		quit, err := w.safeDo(ctx, j)
		cancel()
		if quit {
			w.send(quitMsg{err})
			return
		}
		w.send(jobDoneMsg{w.a.Snapshot()})
	}
}

// safeDo is do, with a panic turned into closing the TUI with an error:
// Bubble Tea only restores the terminal when its own loop ends.
func (w *worker) safeDo(ctx context.Context, j job) (quit bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			quit, err = true, fmt.Errorf("internal error: %v\n%s", r, debug.Stack())
		}
	}()
	return w.do(ctx, j)
}

// do runs one job; quit says the TUI should close (err: it failed to start).
func (w *worker) do(ctx context.Context, j job) (quit bool, err error) {
	a := w.a
	switch j.kind {
	case jobStart:
		if err := w.start(ctx); err != nil {
			return true, err
		}
		return false, nil
	case jobQuit:
		repl.EndSession(ctx, a)
		return true, nil
	case jobRefresh:
		if err := a.RefreshModels(ctx); err != nil {
			w.errln(err)
		}
		return false, nil
	case jobMenu:
		run, prefill := a.CommandMenu()
		if prefill != "" {
			w.send(prefillMsg(prefill))
		}
		if run == "" {
			return false, nil
		}
		j.text = run
	}
	if strings.HasPrefix(j.text, "/") {
		_, quit, err := a.RunCommand(ctx, j.text)
		if err != nil {
			w.errln(err)
		}
		if name, _ := commandName(j.text); name == "help" {
			w.dimln(keysLine)
		}
		if quit {
			repl.EndSession(ctx, a)
			return true, nil
		}
		return false, nil
	}
	w.turn(ctx, j.text)
	return false, nil
}

// turn sends one message; the UI streams the reply and its stats.
func (w *worker) turn(ctx context.Context, text string) {
	a := w.a
	a.PrepareTurn()
	used, _ := a.Sess.ContextUse()
	w.send(turnStartMsg{used: used + chat.EstimateTokens(text)})
	start := time.Now()
	reply, err := a.Sess.Send(ctx, text, func(d dmr.Delta) { w.send(deltaMsg(d)) })
	a.LastReasoning = reply.Reasoning
	w.send(turnEndMsg{})
	a.ReplyNotes(reply, err)
	if err != nil {
		w.errln(err)
		return
	}
	stats := fmt.Sprintf("%.1fs · %d tokens", time.Since(start).Seconds(), reply.Usage.CompletionTokens)
	if reply.Usage.CachedTokens > 0 {
		stats += fmt.Sprintf(" · %d cached", reply.Usage.CachedTokens)
	}
	w.dimln(stats)
}

func (w *worker) dimln(s string) { fmt.Fprintln(w.a.Term.Out, w.a.Term.Dim(s)) }
func (w *worker) errln(err error) {
	fmt.Fprintln(w.a.Term.Out, w.a.Term.Err(err.Error()))
}

// exec runs a program that needs the terminal ($EDITOR) while the TUI
// steps aside.
func (w *worker) exec(cmd *exec.Cmd) error {
	done := make(chan error, 1)
	w.send(execMsg{cmd, done})
	return <-done
}

// commandName is the command a /line runs, after prefix matching, and its
// arguments ("" when it isn't a command or the name is ambiguous).
func commandName(line string) (name, args string) {
	if !strings.HasPrefix(line, "/") {
		return "", ""
	}
	n, args, _ := strings.Cut(line[1:], " ")
	cmd, ok, _ := repl.ResolveCommand(n)
	if !ok {
		return "", ""
	}
	return cmd.Name, strings.TrimSpace(args)
}

// pickers shows burrow's huh pickers inside the TUI. Each call waits for
// the answer, so it must run on the worker, never on the UI loop.
type pickers struct{ send func(tea.Msg) }

func (p pickers) ask(f *huh.Form) error {
	done := make(chan error, 1)
	p.send(formMsg{f, done})
	return <-done
}

func ask[T any](p pickers, f *huh.Form, v *T) (T, error) {
	err := p.ask(f)
	return *v, err
}

func (p pickers) PickModel(m []dmr.Model, c string, notes map[string]string) (string, error) {
	f, v := ui.PickModelForm(m, c, notes)
	return ask(p, f, v)
}
func (p pickers) PickEffort(title string, c chat.Effort, labels map[chat.Effort]string) (chat.Effort, error) {
	f, v := ui.PickEffortForm(title, c, labels)
	return ask(p, f, v)
}
func (p pickers) EditSettings(cur ui.Settings, ch ui.SettingsChoices) (ui.Settings, error) {
	f, v := ui.EditSettingsForm(cur, ch)
	return ask(p, f, v)
}
func (p pickers) PickIndex(t string, items []string) (int, error) {
	f, v := ui.PickIndexForm(t, items)
	return ask(p, f, v)
}
func (p pickers) Confirm(prompt string) (bool, error) {
	f, v := ui.ConfirmForm(prompt)
	return ask(p, f, v)
}
func (p pickers) EditLine(t, s string) (string, error) {
	f, v := ui.EditLineForm(t, s)
	return ask(p, f, v)
}

// ViewDocument shows /view's document in a pane (see repl.DocViewer). It
// doesn't wait: the pane stays open while the chat goes on.
func (p pickers) ViewDocument(title, markdown string) error {
	p.send(docMsg{title, markdown})
	return nil
}

// ConfirmDiff shows a /code diff in its own pane (see repl.DiffConfirmer).
func (p pickers) ConfirmDiff(diff string) (bool, error) {
	done := make(chan diffAnswer, 1)
	p.send(diffMsg{diff, done})
	ans := <-done
	return ans.ok, ans.err
}
