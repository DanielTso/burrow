package repl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/ergochat/readline"
	"golang.org/x/term"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/ui"
)

// lineReader is readline in a terminal, a plain scanner otherwise.
type lineReader interface {
	ReadLine(prompt string) (string, error)
	ReadLineDefault(prompt, def string) (string, error) // def is typed in, ready to edit
	Close()
}

type scanReader struct{ sc *bufio.Scanner }

func (s scanReader) ReadLine(string) (string, error) {
	if s.sc.Scan() {
		return s.sc.Text(), nil
	}
	if err := s.sc.Err(); err != nil {
		return "", err
	}
	return "", io.EOF
}
func (s scanReader) ReadLineDefault(prompt, _ string) (string, error) { return s.ReadLine(prompt) }
func (scanReader) Close()                                             {}

type rlReader struct{ rl *readline.Instance }

func (r rlReader) ReadLine(prompt string) (string, error) { return r.ReadLineDefault(prompt, "") }

func (r rlReader) ReadLineDefault(prompt, def string) (string, error) {
	cfg := r.rl.GetConfig()
	cfg.Prompt = prompt
	r.rl.SetConfig(cfg)
	return r.rl.ReadLineWithDefault(def)
}
func (r rlReader) Close() { r.rl.Close() }

func (a *App) newReader() (lineReader, error) {
	if !a.useReadline(term.IsTerminal(int(os.Stdin.Fd()))) {
		in := a.In
		if in == nil {
			in = os.Stdin
		}
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		return scanReader{sc}, nil
	}
	cfg := &readline.Config{
		HistoryFile:       a.Paths.HistoryFile,
		HistoryLimit:      2000,
		HistorySearchFold: true,
		AutoComplete:      completer{a: a},
		Undo:              true,
	}
	if a.Term.Rich {
		cfg.Painter, cfg.Listener = a.ghostPainter, ghostListener()
	}
	rl, err := readline.NewFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	return rlReader{rl}, nil
}

// Run is the interactive loop. It returns when the user quits.
func Run(ctx context.Context, a *App) error {
	r, err := a.newReader()
	if err != nil {
		return err
	}
	defer r.Close()
	prompt := "› "
	if a.Term.Rich {
		prompt = a.Term.Accent("› ")
	}
	prefill := "" // typed into the next prompt, from the command list
	for {
		if a.Term.Rich {
			a.printf("%s\n", a.status())
		}
		line, err := r.ReadLineDefault(prompt, prefill)
		prefill = ""
		if errors.Is(err, readline.ErrInterrupt) {
			continue // Ctrl-C at the prompt just clears the line
		}
		if err != nil { // io.EOF = Ctrl-D
			EndSession(ctx, a)
			return nil
		}
		text := strings.TrimSpace(line)
		if text == `"""` {
			text = readMulti(r)
		}
		if text == "/" {
			text, prefill = a.commandMenu()
		}
		if text == "" {
			continue
		}
		if handled, quit, err := a.command(ctx, text); handled {
			if err != nil {
				a.printf("%s\n", a.Term.Err(err.Error()))
			}
			if quit {
				EndSession(ctx, a)
				return nil
			}
			continue
		}
		a.turn(ctx, text)
	}
}

// command runs one slash command; Ctrl-C cancels just that command.
func (a *App) command(ctx context.Context, text string) (handled, quit bool, err error) {
	cmdCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	handled, quit, err = Dispatch(cmdCtx, a, text)
	switch {
	case errors.Is(err, ui.ErrCancelled): // a picker closed with Esc: a choice, not a failure
		a.dimln(strings.Replace(err.Error(), ui.ErrCancelled.Error(), "cancelled", 1))
		err = nil
	case err != nil && cmdCtx.Err() != nil && ctx.Err() == nil:
		err = errors.New("cancelled")
	}
	return
}

// commandMenu lists every command in a filterable picker. A command that
// needs words (its Args start with "<") comes back as prefill, to finish
// typing; any other comes back to run. Esc gives neither.
func (a *App) commandMenu() (run, prefill string) {
	reg := Registry()
	rows := make([]string, len(reg))
	for i, c := range reg {
		rows[i] = fmt.Sprintf("/%-10s %s", c.Name, strings.TrimSpace(c.Args+"  "+c.Help))
	}
	i, err := a.Pickers.PickIndex("Commands (/ filters)", rows)
	if err != nil {
		return "", ""
	}
	if strings.HasPrefix(reg[i].Args, "<") {
		return "", "/" + reg[i].Name + " "
	}
	return "/" + reg[i].Name, ""
}

func readMulti(r lineReader) string {
	var lines []string
	for {
		l, err := r.ReadLine("… ")
		if err != nil || strings.TrimSpace(l) == `"""` {
			return strings.Join(lines, "\n")
		}
		lines = append(lines, l)
	}
}

// turn sends one message and shows the reply. Ctrl-C stops just this reply.
func (a *App) turn(ctx context.Context, text string) {
	reqCtx, stopSig := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSig()

	render := ui.NewStreamRenderer(a.Term, ui.GlamourRenderer(a.Term.Style, a.Term.Width))
	start := time.Now()
	st := &turnState{phase: "waiting"}
	model := shortName(a.Sess.Model)
	stopSpin := ui.Spinner(a.Term, func() string { return st.label(model) })

	reply, err := a.Sess.Send(reqCtx, text, func(d dmr.Delta) {
		if d.Reasoning != "" {
			if st.reasoning() && a.ThinkAlways {
				stopSpin()
			}
			if a.ThinkAlways {
				a.printf("%s", a.Term.Dim(d.Reasoning))
			}
		}
		if d.Content != "" {
			if was, thought, n := st.answering(); was != "answering" {
				stopSpin()
				if was == "thinking" {
					if a.ThinkAlways {
						a.printf("\n\n")
					} else {
						a.dimln(ui.ThinkingLine(thought, n))
					}
				}
			}
			render.Write(d.Content)
		}
	})
	stopSpin()
	render.Close()
	a.LastReasoning = reply.Reasoning
	if reply.Interrupted && err == nil {
		a.dimln("(stopped)")
	}
	if reply.Warning != "" { // after the redraw, so it can't be erased
		a.warnln(reply.Warning)
	}
	if reply.CutOff {
		a.dimln("✂ reply hit the length limit · " + cutOffHint(a.Sess.Effort, a.Sess.Caps))
	}
	if reply.Trimmed > 0 {
		a.dimln(fmt.Sprintf("↺ trimmed %d old messages to fit %s's %dk context", reply.Trimmed, shortName(a.Sess.Model), a.Sess.Caps.Context/1024))
	}
	if err != nil {
		a.printf("%s\n", a.Term.Err(err.Error()))
		return
	}
	if a.Term.Rich {
		stats := fmt.Sprintf("%.1fs · %d tokens", time.Since(start).Seconds(), reply.Usage.CompletionTokens)
		if reply.Usage.CachedTokens > 0 {
			stats += fmt.Sprintf(" · %d cached", reply.Usage.CachedTokens)
		}
		a.dimln(stats)
	}
}

// turnState is shared by the reply callback and the spinner goroutine.
type turnState struct {
	mu          sync.Mutex
	phase       string // waiting -> thinking -> answering
	thinkStart  time.Time
	thinkTokens int
}

func (s *turnState) label(model string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == "thinking" {
		return fmt.Sprintf("thinking… %ds · %d tokens", int(time.Since(s.thinkStart).Seconds()), s.thinkTokens)
	}
	return "waiting for " + model + "…"
}

// reasoning counts a reasoning piece; it reports whether thinking just began.
func (s *turnState) reasoning() (started bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == "waiting" {
		s.phase, s.thinkStart, started = "thinking", time.Now(), true
	}
	s.thinkTokens++
	return started
}

// answering switches to the answer and returns the phase before, how long
// thinking took and its token count.
func (s *turnState) answering() (was string, thought time.Duration, tokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	was, s.phase = s.phase, "answering"
	return was, time.Since(s.thinkStart), s.thinkTokens
}

func shortName(m string) string { return chat.ShortName(m) }

// cutOffHint says how to get the rest of a reply that hit the length limit.
// Only a model whose effort caps replies gets longer ones from /effort high.
func cutOffHint(e chat.Effort, c chat.Caps) string {
	if e != chat.High && chat.ReplyLimit(e, c) > 0 {
		return "/effort high for longer answers, or say “continue”"
	}
	return "say “continue” for the rest"
}

// completer tab-completes command names, model ids and session ids.
type completer struct{ a *App }

func (c completer) Do(line []rune, pos int) ([][]rune, int) {
	s := string(line[:pos])
	if !strings.HasPrefix(s, "/") {
		return nil, 0
	}
	var cands []string
	word := s
	if name, arg, hasArg := strings.Cut(s[1:], " "); !hasArg {
		word = s[1:]
		for _, cmd := range Registry() {
			cands = append(cands, cmd.Name)
		}
	} else {
		word = arg
		switch name {
		case "model", "rm", "pull":
			for _, m := range c.a.Models {
				cands = append(cands, chat.ShortName(m.ID), m.ID)
			}
		case "resume", "export":
			if ss, err := c.a.Store.Sessions(20); err == nil {
				for _, x := range ss {
					cands = append(cands, x.ID)
				}
			}
		case "effort":
			cands = []string{"off", "low", "med", "high"}
		case "think":
			cands = []string{"always", "auto"}
		case "temp":
			cands = tempPresets
		case "memory":
			cands = []string{"on", "off"}
		case "code":
			if i := strings.LastIndex(arg, " "); i >= 0 {
				word = arg[i+1:]
			}
			if strings.HasPrefix(word, "@") {
				cands = c.a.completePath(word)
			}
		}
	}
	var out [][]rune
	for _, cand := range cands {
		if strings.HasPrefix(cand, word) {
			out = append(out, []rune(cand[len(word):]))
		}
	}
	return out, len([]rune(word))
}

// useReadline: line editing whenever input is a real terminal. Colour
// (NO_COLOR, --plain) has nothing to do with it.
func (a *App) useReadline(stdinTTY bool) bool { return a.In == nil && stdinTTY }
