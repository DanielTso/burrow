// Command burrow is a terminal chat for models served by Docker Model Runner.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/memory"
	"burrow/internal/repl"
	"burrow/internal/store"
	"burrow/internal/ui"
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
	model := fs.String("m", "", "model to use, e.g. ai/qwen3:4B")
	effort := fs.String("e", "", "effort: off, low, med or high")
	url := fs.String("url", "", "Model Runner base URL (default: auto-detect)")
	noMemory := fs.Bool("no-memory", false, "don't read or write memory, don't save this chat")
	plain := fs.Bool("plain", false, "no colors or formatting")
	showVersion := fs.Bool("version", false, "print version and exit")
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
	if err := a.RefreshModels(ctx); err != nil {
		return fail(1, "%v", err)
	}
	if len(a.Models) == 0 {
		return fail(1, "no models yet — pull one first: docker model pull ai/qwen3:4B")
	}

	chosen := *model
	if chosen == "" {
		chosen = cfg.Model
	}
	if chosen == "" {
		if oneShot || !t.Rich {
			return fail(1, "no model selected; use -m <model> (see: docker model ls)")
		}
		if chosen, err = a.Pickers.PickModel(a.Models, ""); err != nil {
			return fail(1, "%v", err)
		}
	}
	if err := a.StartSession(ctx, chosen, *noMemory); err != nil {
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
	if !isTTY(stdin) {
		b, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "burrow: reading stdin: %v\n", err)
			return 1
		}
		if in := strings.TrimRight(string(b), "\n"); in != "" {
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
	ctxWin := a.Sess.Caps.Context
	if n := chat.EstimateTokens(text); n > ctxWin*85/100 {
		fmt.Fprintf(stderr, "burrow: input is ~%d tokens; %s context is %d (set [models.%q] context or split the input)\n",
			n, a.Sess.Model, ctxWin, a.Sess.Model)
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
	if reply.Interrupted {
		return 130
	}
	return 0
}
