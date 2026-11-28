// Package repl is burrow's interactive loop and slash commands.
package repl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/memory"
	"burrow/internal/store"
	"burrow/internal/ui"
)

// Pickers are the interactive prompts, behind an interface so tests can fake them.
type Pickers interface {
	PickModel(models []dmr.Model, current string) (string, error)
	PickEffort(current chat.Effort) (chat.Effort, error)
	PickIndex(title string, items []string) (int, error)
	Confirm(prompt string) (bool, error)
	EditLine(title, initial string) (string, error)
}

// TermPickers uses the real huh prompts.
type TermPickers struct{}

func (TermPickers) PickModel(m []dmr.Model, c string) (string, error) { return ui.PickModel(m, c) }
func (TermPickers) PickEffort(c chat.Effort) (chat.Effort, error)     { return ui.PickEffort(c) }
func (TermPickers) PickIndex(t string, i []string) (int, error)       { return ui.PickIndex(t, i) }
func (TermPickers) Confirm(p string) (bool, error)                    { return ui.Confirm(p) }
func (TermPickers) EditLine(t, s string) (string, error)              { return ui.EditLine(t, s) }

// App is everything a running burrow needs.
type App struct {
	Cfg     config.Config
	Paths   config.Paths
	DMR     *dmr.Client
	Chat    chat.Chatter // usually DMR; fakeable
	Store   *store.Store
	Mem     memory.Memory
	Term    ui.Term
	Pickers Pickers
	Getenv  func(string) string
	In      io.Reader // input when not a terminal (tests, pipes)
	Err     io.Writer // diagnostics (stderr in one-shot); nil = Term.Out
	Cwd     string

	Sess          *chat.Session
	Models        []dmr.Model
	LastReasoning string
	ThinkAlways   bool
	configured    map[string]bool
}

func (a *App) printf(format string, args ...any) { fmt.Fprintf(a.Term.Out, format, args...) }
func (a *App) dimln(s string)                    { a.printf("%s\n", a.Term.Dim(s)) }
func (a *App) okln(s string)                     { a.printf("%s\n", a.Term.OK(s)) }

// warnln prints a diagnostic where it can't end up inside an answer:
// a.Err when set (stderr in one-shot mode), else the terminal.
func (a *App) warnln(s string) {
	if a.Err != nil {
		fmt.Fprintln(a.Err, "burrow: "+s)
		return
	}
	a.dimln(s)
}

func (a *App) RefreshModels(ctx context.Context) error {
	ms, err := a.DMR.ListModels(ctx)
	if err != nil {
		return err
	}
	a.Models = ms
	return nil
}

// resolveModel matches name against local models: exact id, then id without
// its tag, then with an "ai/" namespace added.
func (a *App) resolveModel(name string) (dmr.Model, error) {
	name = strings.TrimSpace(name)
	cands := []string{name}
	if !strings.Contains(name, "/") {
		cands = append(cands, "ai/"+name)
	}
	for _, c := range cands {
		for _, m := range a.Models {
			if strings.EqualFold(m.ID, c) {
				return m, nil
			}
		}
		for _, m := range a.Models {
			if i := strings.LastIndex(m.ID, ":"); i > 0 && strings.EqualFold(m.ID[:i], c) {
				return m, nil
			}
		}
	}
	return dmr.Model{}, fmt.Errorf("no local model %q — see /models, or /pull %s", name, name)
}

func (a *App) capsFor(m dmr.Model) chat.Caps {
	return chat.CapsFor(m, a.Cfg.Models, a.Cfg.Context)
}

// configure applies context size (and the thinking budget for thinking
// models) the first time a model is used, or when force is set. DMR refuses
// to reconfigure a loaded model, so on that answer the model is unloaded
// and the request retried; it reloads with the new settings on next use.
func (a *App) configure(ctx context.Context, model string, caps chat.Caps, eff chat.Effort, force bool) error {
	if a.configured == nil {
		a.configured = map[string]bool{}
	}
	if a.configured[model] && !force {
		return nil
	}
	req := dmr.ConfigureRequest{Model: model, ContextSize: caps.Context}
	if caps.Thinking {
		if b, ok := chat.BudgetFor(eff); ok {
			req.Llamacpp = &dmr.LlamacppOpts{ReasoningBudget: &b}
		}
	}
	err := a.DMR.Configure(ctx, req)
	if errors.Is(err, dmr.ErrRunnerActive) {
		if err = a.DMR.Unload(ctx, model); err == nil {
			err = a.DMR.Configure(ctx, req)
		}
	}
	if err != nil {
		return fmt.Errorf("couldn't configure %s: %w", model, err)
	}
	a.configured[model] = true
	return nil
}

// configureOrWarn is configure for callers that can carry on without it.
func (a *App) configureOrWarn(ctx context.Context, model string, caps chat.Caps, eff chat.Effort) {
	if err := a.configure(ctx, model, caps, eff, false); err != nil {
		a.warnln(err.Error())
	}
}

func (a *App) memoryText() string {
	if !a.Cfg.Memory.Enabled {
		return ""
	}
	t, over, err := a.Mem.Load()
	if err != nil {
		a.warnln("memory: " + err.Error())
		return ""
	}
	if over {
		a.warnln(fmt.Sprintf("memory: USER.md is over %d tokens — trim it with /forget or /memory", a.Mem.MaxTokens))
	}
	return t
}

// StartSession begins a fresh session on model.
func (a *App) StartSession(ctx context.Context, model string, incognito bool) error {
	m, err := a.resolveModel(model)
	if err != nil {
		return err
	}
	eff, err := chat.ParseEffort(a.Cfg.Effort)
	if err != nil {
		eff = chat.Med
	}
	if a.Sess != nil {
		eff = a.Sess.Effort
	}
	caps := a.capsFor(m)
	mem := ""
	if !incognito {
		mem = a.memoryText()
	}
	s, err := chat.NewSession(a.Store, a.Chat, m.ID, caps, eff, mem, incognito)
	if err != nil {
		return err
	}
	a.Sess = s
	a.configureOrWarn(ctx, m.ID, caps, eff)
	return nil
}

func (a *App) displayCwd() string {
	cwd := a.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if home, err := os.UserHomeDir(); err == nil && (cwd == home || strings.HasPrefix(cwd, home+string(filepath.Separator))) {
		cwd = "~" + cwd[len(home):]
	}
	return cwd
}

func (a *App) status() string {
	mem := a.Cfg.Memory.Enabled && !a.Sess.Incognito
	s := ui.StatusBar(a.Term, a.Sess.Model, chat.Describe(a.Sess.Effort, a.Sess.Caps), mem, a.displayCwd())
	if a.Sess.Incognito {
		s += a.Term.Dim(" · incognito")
	}
	return s
}
