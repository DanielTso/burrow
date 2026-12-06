// Package repl is burrow's interactive loop and slash commands.
package repl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"burrow/internal/chat"
	"burrow/internal/config"
	"burrow/internal/dmr"
	"burrow/internal/hw"
	"burrow/internal/memory"
	"burrow/internal/store"
	"burrow/internal/ui"
	"burrow/internal/web"
)

// Pickers are the interactive prompts, behind an interface so tests can fake them.
type Pickers interface {
	// PickModel shows the models; notes maps a model id to a short remark for its row.
	PickModel(models []dmr.Model, current string, notes map[string]string) (string, error)
	PickEffort(title string, current chat.Effort, labels map[chat.Effort]string) (chat.Effort, error)
	EditSettings(cur ui.Settings, ch ui.SettingsChoices) (ui.Settings, error)
	PickIndex(title string, items []string) (int, error)
	Confirm(prompt string) (bool, error)
	EditLine(title, initial string) (string, error)
}

// TermPickers uses the real huh prompts.
type TermPickers struct{}

func (TermPickers) PickModel(m []dmr.Model, c string, notes map[string]string) (string, error) {
	return ui.PickModel(m, c, notes)
}
func (TermPickers) PickEffort(title string, c chat.Effort, labels map[chat.Effort]string) (chat.Effort, error) {
	return ui.PickEffort(title, c, labels)
}
func (TermPickers) EditSettings(cur ui.Settings, ch ui.SettingsChoices) (ui.Settings, error) {
	return ui.EditSettings(cur, ch)
}
func (TermPickers) PickIndex(t string, i []string) (int, error) { return ui.PickIndex(t, i) }
func (TermPickers) Confirm(p string) (bool, error)              { return ui.Confirm(p) }
func (TermPickers) EditLine(t, s string) (string, error)        { return ui.EditLine(t, s) }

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
	HW      *hw.Memory // memory models can use here; nil when unknown or Model Runner is elsewhere
	// Exec runs a program that takes over the terminal ($EDITOR); a
	// full-screen front end sets it to step aside meanwhile. nil runs it here.
	Exec func(*exec.Cmd) error
	// PullInBackground starts a download the user can chat through (the
	// TUI's models panel); nil: /browse pulls in the foreground.
	PullInBackground func(ref string)
	// Web searches and reads pages for the model; nil when there's no key.
	Web web.Provider
	// TurnHook sends a message the way the front end shows replies (the
	// TUI's own turn); nil: the inline turn. /web uses it.
	TurnHook func(ctx context.Context, text string)

	turnSources []string        // pages the current reply drew on, shown after it
	turnURLs    map[string]bool // pages searches returned this turn: read_page may read these without asking
	webTurn     *webTurn        // set by /web for the turn it starts
	beforeStep  func()          // the inline turn's: stop the spinner before a tool step

	Sess          *chat.Session
	Models        []dmr.Model
	LastReasoning string
	ThinkAlways   bool
	configured    map[string]int       // window in effect after trying an explicit context this run
	discovered    map[string]int       // context size Model Runner reported
	usedAt        map[string]time.Time // when burrow last finished using each model (see markUsed)

	incognitoStore *store.Store // /code's in-memory journal for the incognito chat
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

// resolveModel finds the local model a user means (see chat.Match).
func (a *App) resolveModel(name string) (dmr.Model, error) {
	return chat.Match(a.Models, name)
}

func (a *App) capsFor(m dmr.Model) chat.Caps {
	return chat.CapsFor(m, a.Cfg.Models, a.Cfg.Context)
}

// fallbackContext is the window burrow sets when neither the config nor
// Model Runner has one.
const fallbackContext = 8192

// useModel works out a model's caps for a session and warns when the model
// won't fit this machine at the window it settled on. Every way into a model
// (start, /model, /resume) goes through here.
func (a *App) useModel(ctx context.Context, m dmr.Model, eff chat.Effort) chat.Caps {
	caps := a.settleContext(ctx, m, eff)
	a.warnIfTooBig(ctx, m, caps.Context)
	return caps
}

// settleContext sets the context window: the user's (config) when set, else
// what Model Runner has stored, else 8k.
// burrow configures Model Runner to apply an explicit context that differs,
// or the 8k fallback when Model Runner has none: without a context size,
// llama.cpp sizes its cache to fill the GPU's free memory, which can starve
// the desktop on a shared-memory GPU. It never unloads a model another app
// may be using.
func (a *App) settleContext(ctx context.Context, m dmr.Model, eff chat.Effort) chat.Caps {
	caps := a.capsFor(m)
	if a.discovered == nil {
		a.discovered, a.configured = map[string]int{}, map[string]int{}
	}
	found, ok := a.discovered[m.ID]
	if !ok {
		found, _ = a.DMR.ContextSize(ctx, m.ID) // no answer: fall back quietly
		a.discovered[m.ID] = found
	}
	if !caps.ContextExplicit {
		if found > 0 {
			caps.Context = found
			return caps
		}
		caps.Context = fallbackContext
	}
	if found == caps.Context {
		return caps
	}
	if w, ok := a.configured[m.ID]; ok { // tried this run: reuse the outcome
		caps.Context = w
		return caps
	}
	err := a.DMR.Configure(ctx, a.configureRequest(m.ID, caps.Context, caps, eff))
	switch {
	case errors.Is(err, dmr.ErrRunnerActive):
		a.warnln(shortName(m.ID) + " is busy (another app is using it) — burrow will use its current settings")
	case err != nil:
		a.warnln(fmt.Sprintf("couldn't configure %s: %v", m.ID, err))
	default:
		a.discovered[m.ID] = caps.Context
	}
	if err != nil && found > 0 { // not applied: the model runs with what it had
		caps.Context = found
	}
	a.configured[m.ID] = caps.Context
	return caps
}

// configureRequest builds a full configuration: Model Runner replaces the
// stored one, so the context size is always sent along with the budget.
func (a *App) configureRequest(model string, window int, caps chat.Caps, eff chat.Effort) dmr.ConfigureRequest {
	req := dmr.ConfigureRequest{Model: model, ContextSize: window}
	if chat.UsesBudget(caps) {
		if b, ok := chat.BudgetFor(eff); ok {
			req.Llamacpp = &dmr.LlamacppOpts{ReasoningBudget: &b}
		}
	}
	return req
}

// applyEffort sets a thinking model's budget. It is the one place burrow
// reloads a model on purpose, so it unloads on 409 and retries.
func (a *App) applyEffort(ctx context.Context, eff chat.Effort) (bool, error) {
	s := a.Sess
	window := s.Caps.Context
	if !s.Caps.ContextExplicit && a.discovered[s.Model] <= 0 {
		ok, err := a.Pickers.Confirm(fmt.Sprintf("this reloads %s at %dk context; continue?", shortName(s.Model), window/1024))
		if err != nil || !ok {
			return false, err
		}
	}
	a.dimln("reloading " + shortName(s.Model) + " to apply effort…")
	req := a.configureRequest(s.Model, window, s.Caps, eff)
	err := a.DMR.Configure(ctx, req)
	if errors.Is(err, dmr.ErrRunnerActive) {
		if err = a.DMR.Unload(ctx, s.Model); err == nil {
			err = a.DMR.Configure(ctx, req)
		}
	}
	if err != nil {
		return false, fmt.Errorf("couldn't configure %s: %w", s.Model, err)
	}
	a.discovered[s.Model] = window
	return true, nil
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
	caps := a.useModel(ctx, m, eff)
	mem := ""
	if !incognito {
		mem = a.memoryText()
	}
	s, err := chat.NewSession(a.Store, a.chatter(), m.ID, caps, eff, mem, incognito)
	if err != nil {
		return err
	}
	if a.Sess != nil {
		s.Temp = a.Sess.Temp
	}
	if a.incognitoStore != nil {
		a.incognitoStore.Close()
		a.incognitoStore = nil
	}
	if incognito {
		if a.incognitoStore, err = store.Open(":memory:"); err != nil {
			return err
		}
	}
	a.Sess = s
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

// effortLabels says what each effort level does on the current model.
func (a *App) effortLabels() map[chat.Effort]string {
	l := map[chat.Effort]string{}
	for _, e := range []chat.Effort{chat.Off, chat.Low, chat.Med, chat.High} {
		l[e] = chat.Describe(e, a.Sess.Caps, nil)
	}
	return l
}

func (a *App) status() string {
	mem := a.Cfg.Memory.Enabled && !a.Sess.Incognito
	used, est := a.Sess.ContextUse()
	s := ui.StatusBar(a.Term, a.Sess.Model, chat.Describe(a.Sess.Effort, a.Sess.Caps, a.Sess.Temp), mem, used, a.Sess.Caps.Context, est, a.displayCwd())
	if a.Sess.Incognito {
		s += a.Term.Dim(" · incognito")
	}
	return s
}
