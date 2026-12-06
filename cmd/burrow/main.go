// Command burrow is a terminal chat for models served by Docker Model Runner.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/memory"
	"burrow/internal/repl"
	"burrow/internal/store"
	"burrow/internal/tui"
	"burrow/internal/ui"
	"burrow/internal/web"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

func isTTY(x any) bool {
	f, ok := x.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer, env func(string) string) int {
	fs := flag.NewFlagSet("burrow", flag.ContinueOnError)
	fs.SetOutput(stderr)
	prompt := fs.String("p", "", "ask one question, print the answer and exit (stdin is appended if piped)")
	model := fs.String("m", "", "model to use, e.g. ai/qwen3:4b")
	effort := fs.String("e", "", "effort: off, low, med or high")
	url := fs.String("url", "", "Model Runner base URL (default: auto-detect)")
	noMemory := fs.Bool("no-memory", false, "don't read or write memory, don't save this chat")
	plain := fs.Bool("plain", false, "no colors or formatting")
	showVersion := fs.Bool("version", false, "print version and exit")
	doctor := fs.Bool("doctor", false, "check this machine and Model Runner for running local models, then exit")
	fullScreen := fs.Bool("tui", false, "full-screen app with live panels (chats, thinking, models, machine)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: burrow [flags]            interactive chat\n       burrow -p \"question\"     one answer, then exit\n       cat file | burrow -p \"summarize\"\n\nflags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "burrow %s\n", version)
		return 0
	}
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "burrow: "+format+"\n", a...)
		return code
	}

	home, _ := os.UserHomeDir()
	paths := config.ResolvePaths(env, home)
	cfg, warns, err := config.Load(paths.ConfigFile)
	if err != nil {
		return fail(2, "%v", err)
	}
	for _, w := range warns {
		fmt.Fprintln(stderr, "burrow: "+w)
	}
	if *effort != "" {
		e, err := chat.ParseEffort(*effort)
		if err != nil {
			return fail(2, "%v", err)
		}
		cfg.Effort = string(e)
	}
	if *noMemory {
		cfg.Memory.Enabled = false
	}
	if *plain {
		cfg.Render = "plain"
	}

	oneShot := *prompt != "" || !isTTY(stdin)
	if *fullScreen && (oneShot || !isTTY(stdout)) {
		return fail(2, "--tui needs a terminal; it can't be used with -p, piped input or redirected output")
	}
	var t ui.Term
	if f, ok := stdout.(*os.File); ok && !oneShot {
		t = ui.Detect(f, cfg.Render == "plain")
	} else {
		t = ui.Term{Out: stdout, Width: func() int { return 80 }, Height: func() int { return 24 }, Style: "dark"}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if !oneShot {
		cancel() // interactive mode handles Ctrl-C per reply
		ctx = context.Background()
	}

	explicit := *url
	if explicit == "" {
		explicit = env("BURROW_DMR_URL")
	}
	if explicit == "" {
		explicit = cfg.URL
	}
	base, err := dmr.Resolve(ctx, explicit, dmr.DefaultCandidates)
	if err != nil {
		return fail(1, "%v", err)
	}
	client := dmr.New(base)
	if *doctor {
		a := &repl.App{Cfg: cfg, DMR: client, Term: t, Getenv: env}
		a.DetectHW()
		if err := repl.Doctor(ctx, a); err != nil {
			return fail(1, "%v", err)
		}
		return 0
	}

	st, err := store.Open(paths.DB)
	if err != nil {
		return fail(1, "%v", err)
	}
	defer st.Close()

	a := &repl.App{
		Cfg: cfg, Paths: paths, DMR: client, Chat: client, Store: st, Term: t,
		Mem:     memory.Memory{Path: paths.MemoryFile, MaxTokens: cfg.Memory.MaxTokens},
		Pickers: repl.TermPickers{}, Getenv: env,
	}
	a.DetectHW()
	if key := cmp.Or(env("TAVILY_API_KEY"), cfg.Web.TavilyKey); key != "" {
		base := env("BURROW_TAVILY_URL") // for tests: a local or https server
		if !web.SafeBaseURL(base) {
			return fail(2, "BURROW_TAVILY_URL must be https, or http to localhost (the key would travel in clear)")
		}
		a.Web = &web.Tavily{Key: key, BaseURL: base}
	}
	if oneShot {
		a.Err = stderr // keep diagnostics out of the answer
	}
	if err := a.RefreshModels(ctx); err != nil {
		return fail(1, "%v", err)
	}
	if len(a.Models) == 0 {
		return fail(1, "no models yet — pull one first: docker model pull ai/qwen3:4b")
	}

	errNoModel := errors.New("no model selected; use -m <model> (see: docker model ls)")
	start := func(ctx context.Context) error {
		chosen := *model
		if chosen == "" {
			chosen = cfg.Model
		}
		if chosen == "" {
			if oneShot { // the picker needs a terminal, not colour (NO_COLOR / --plain still get it)
				return errNoModel
			}
			var err error
			if chosen, err = a.PickModel(""); errors.Is(err, ui.ErrCancelled) {
				return errNoModel
			} else if err != nil {
				return err
			}
		}
		return a.StartSession(ctx, chosen, *noMemory)
	}
	if *fullScreen {
		if err := tui.Run(a, start, stdout); err != nil {
			return fail(1, "%v", err)
		}
		return 0
	}
	if err := start(ctx); err != nil {
		return fail(1, "%v", err)
	}

	if oneShot {
		return oneShotRun(ctx, a, *prompt, stdin, stdout, stderr)
	}
	if err := repl.Run(context.Background(), a); err != nil {
		return fail(1, "%v", err)
	}
	return 0
}

func oneShotRun(ctx context.Context, a *repl.App, prompt string, stdin io.Reader, stdout, stderr io.Writer) int {
	text := prompt
	ctxWin := a.Sess.Caps.Context
	if !isTTY(stdin) {
		b, err := readStdin(ctx, stdin, int64(ctxWin)*4, stderr)
		if ctx.Err() != nil {
			return 130
		}
		if err != nil {
			fmt.Fprintf(stderr, "burrow: reading stdin: %v\n", err)
			return 1
		}
		if in := strings.TrimRight(b, "\n"); in != "" {
			if text != "" {
				text += "\n\n"
			}
			text += in
		}
	}
	if strings.TrimSpace(text) == "" {
		fmt.Fprintln(stderr, "burrow: nothing to ask — use -p \"question\" or pipe text in")
		return 2
	}
	// The system prompt and memory are sent too, and the reply needs room.
	room := ctxWin - 256
	if n := chat.EstimateTokens(a.Sess.SystemPrompt() + text); n > room {
		fmt.Fprintf(stderr, "burrow: input is ~%d tokens or more; %s context is %d, about %d of it for input (set [models.%q] context or split the input)\n",
			n, a.Sess.Model, ctxWin, room, a.Sess.Model)
		return 2
	}
	var last byte
	reply, err := a.Sess.Send(ctx, text, func(d dmr.Delta) {
		if d.Content != "" {
			io.WriteString(stdout, d.Content)
			last = d.Content[len(d.Content)-1]
		}
	})
	if last != 0 && last != '\n' {
		io.WriteString(stdout, "\n")
	}
	if err != nil {
		fmt.Fprintf(stderr, "burrow: %v\n", err)
		return 1
	}
	if reply.Warning != "" {
		fmt.Fprintf(stderr, "burrow: %s\n", reply.Warning)
	}
	if reply.CutOff {
		msg := "burrow: ✂ reply hit the length limit"
		if a.Sess.Effort != chat.High && chat.ReplyLimit(a.Sess.Effort, a.Sess.Caps) > 0 {
			msg += " · -e high for longer answers"
		}
		fmt.Fprintln(stderr, msg)
	}
	if reply.Interrupted {
		return 130
	}
	return 0
}

// stdinHintAfter is how long one-shot mode waits on silent piped input
// before saying so on stderr.
var stdinHintAfter = 3 * time.Second

// readStdin reads piped input for one-shot mode. It gives up on Ctrl-C (an
// open pipe that never closes must not trap the user), says what it's
// waiting for if nothing arrives for a while, and reads at most max+1 bytes
// so a huge pipe is rejected without loading all of it.
func readStdin(ctx context.Context, r io.Reader, max int64, stderr io.Writer) (string, error) {
	type result struct {
		b   []byte
		err error
	}
	got := make(chan result, 1)
	go func() {
		b, err := io.ReadAll(io.LimitReader(r, max+1))
		got <- result{b, err}
	}()
	hint := time.NewTimer(stdinHintAfter)
	defer hint.Stop()
	for {
		select {
		case res := <-got:
			return string(res.b), res.err
		case <-hint.C:
			fmt.Fprintln(stderr, "burrow: waiting for input on stdin… (Ctrl-D ends it; add </dev/null to skip it)")
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}
