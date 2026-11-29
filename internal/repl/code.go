package repl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"burrow/internal/code"
	"burrow/internal/ui"
)

const codeUsage = "usage: /code <what to fix> @file [@file…]"

// parseCodeArgs splits "/code" arguments: @words are paths, the rest is the task.
func parseCodeArgs(args string) (task string, paths []string) {
	var words []string
	for _, w := range strings.Fields(args) {
		if strings.HasPrefix(w, "@") {
			if p := w[1:]; p != "" {
				paths = append(paths, p)
			}
			continue
		}
		words = append(words, w)
	}
	return strings.Join(words, " "), paths
}

func (a *App) codeDir() (string, error) {
	if a.Cwd != "" {
		return a.Cwd, nil
	}
	return os.Getwd()
}

func (a *App) home() string {
	if h := a.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// journal is the store, or memory for an incognito chat.
func (a *App) journal() code.Journal {
	if a.Sess != nil && a.Sess.Incognito {
		if a.codeMemSess != a.Sess {
			a.codeMem, a.codeMemSess = code.NewMemJournal(), a.Sess
		}
		return a.codeMem
	}
	return a.Store
}

func (a *App) workspace() (*code.Workspace, error) {
	if a.Getenv("BURROW_DOCKER") == "1" {
		return nil, errors.New("/code needs the installed burrow binary; it isn't available in the Docker image")
	}
	dir, err := a.codeDir()
	if err != nil {
		return nil, err
	}
	return code.OpenWorkspace(dir, a.home())
}

// checkFor is the check to run in dir, asking the owner once per directory.
func (a *App) checkFor(ws *code.Workspace, j code.Journal) ([]string, error) {
	argv, err := code.CheckArgv(a.Cfg.Code.Check, ws.Dir())
	if err != nil || argv == nil {
		return nil, err
	}
	key := strings.Join(argv, " ")
	ok, known, err := j.CheckApproval(ws.Dir(), key)
	if err != nil {
		return nil, err
	}
	if !known {
		ok, err = a.Pickers.Confirm(fmt.Sprintf("run `%s` after each /code edit in %s?", key, ws.Dir()))
		if err != nil {
			return nil, err
		}
		if err := j.SetCheckApproval(ws.Dir(), key, ok); err != nil {
			a.warnln("couldn't remember that answer: " + err.Error())
		}
	}
	if !ok {
		return nil, nil
	}
	return argv, nil
}

func cmdCode(ctx context.Context, a *App, args string) error {
	task, paths := parseCodeArgs(args)
	switch {
	case len(paths) > 3:
		return errors.New("/code takes up to 3 files")
	case len(paths) == 0 || task == "":
		return errors.New(codeUsage)
	}
	ws, err := a.workspace()
	if err != nil {
		return err
	}
	defer ws.Close()
	j := a.journal()
	check, err := a.checkFor(ws, j)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	r := &code.Runner{Chat: a.Chat, Model: a.Sess.Model, Window: a.Sess.Caps.Context, WS: ws, Check: check, Journal: j, UI: replUI{a}}
	_, err = r.Run(ctx, task, paths)
	return err
}

// replUI is the terminal side of /code.
type replUI struct{ a *App }

func (u replUI) Status(l string) { u.a.dimln(l) }
func (u replUI) Say(l string) {
	if s, ok := strings.CutPrefix(l, "✓ "); ok {
		u.a.okln(s)
		return
	}
	u.a.dimln(l)
}
func (u replUI) Writing() func() { return ui.Spinner(u.a.Term, func() string { return "writing…" }) }
func (u replUI) ConfirmDiff(diff string) (bool, error) {
	t := u.a.Term
	for _, l := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"), strings.HasPrefix(l, "@@"), strings.HasPrefix(l, `\`):
			l = t.Dim(l)
		case strings.HasPrefix(l, "+"):
			l = t.Added(l)
		case strings.HasPrefix(l, "-"):
			l = t.Removed(l)
		}
		u.a.printf("  %s\n", l)
	}
	return u.a.Pickers.Confirm("apply? [y/n]")
}

func cmdUndo(ctx context.Context, a *App, _ string) error {
	ws, err := a.workspace()
	if err != nil {
		return err
	}
	defer ws.Close()
	j := a.journal()
	st, found, err := j.LastApplied(ws.Dir())
	if err != nil {
		return err
	}
	if !found {
		a.dimln("nothing to undo here")
		return nil
	}
	current := map[string]string{}
	var changed []string
	for _, f := range st.Files {
		c, err := ws.Read(f.Path)
		if err == nil {
			current[f.Path] = c
		}
		if err != nil || code.SHA(c) != f.AfterSHA {
			changed = append(changed, f.Path)
		}
	}
	if len(changed) > 0 {
		what := strings.Join(changed, ", ") + " changed"
		ok, err := a.Pickers.Confirm(what + " since /code wrote it; undo anyway?")
		if err != nil || !ok {
			return err
		}
	}
	var restored []string
	for _, f := range st.Files {
		if err := ws.WriteAtomic(f.Path, f.Before); err != nil {
			for _, p := range restored {
				ws.WriteAtomic(p, current[p])
			}
			return fmt.Errorf("couldn't restore %s: %w", f.Path, err)
		}
		restored = append(restored, f.Path)
	}
	if err := j.MarkUndone(st.ID); err != nil {
		return err
	}
	a.okln("restored " + strings.Join(restored, ", "))
	return nil
}

// completePath completes an @path word against the working directory.
func (a *App) completePath(word string) []string {
	dir, err := a.codeDir()
	if err != nil {
		return nil
	}
	p := strings.TrimPrefix(word, "@")
	sub, prefix := path.Split(p)
	if strings.Contains(sub, "..") {
		return nil
	}
	ents, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(sub)))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if n == ".git" || (strings.HasPrefix(n, ".") && !strings.HasPrefix(prefix, ".")) || !strings.HasPrefix(n, prefix) {
			continue
		}
		if e.IsDir() {
			n += "/"
		}
		out = append(out, "@"+sub+n)
	}
	sort.Strings(out)
	return out
}
