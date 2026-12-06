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

// journal is the store, or the in-memory one for an incognito chat.
func (a *App) journal() code.Journal {
	if a.Sess.Incognito {
		return a.incognitoStore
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
	if task == "" || len(paths) > 0 { // a task alone is fine: burrow suggests files
		if err := code.CheckArgs(task, paths); err != nil {
			return err
		}
	}
	ws, err := a.workspace()
	if err != nil {
		return err
	}
	defer ws.Close()
	if len(paths) == 0 {
		p, err := a.pickFile(ws, task)
		if err != nil {
			return err
		}
		paths = []string{p}
	}
	j := a.journal()
	check, err := a.checkFor(ws, j)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	r := &code.Runner{Chat: a.chatter(), Model: a.Sess.Model, Window: a.Sess.Caps.Context, WS: ws, Check: check, Journal: j, UI: replUI{a}}
	res, err := r.Run(ctx, task, paths)
	if err != nil {
		return err
	}
	if res.Stop == "" {
		a.okln(res.Summary(check))
	} else {
		a.dimln(res.Summary(check))
	}
	return nil
}

// pickFile offers the files that best match the task, for a /code that
// names none.
func (a *App) pickFile(ws *code.Workspace, task string) (string, error) {
	ps, err := code.Suggest(ws, task, 3)
	if err != nil {
		return "", err
	}
	if len(ps) == 0 {
		return "", errors.New("no file here matches those words; name it with @file")
	}
	i, err := a.Pickers.PickIndex("Which file should /code edit?", ps)
	if err != nil {
		return "", err
	}
	return ps[i], nil
}

// replUI is the terminal side of /code.
type replUI struct{ a *App }

func (u replUI) Status(l string) { u.a.dimln(l) }
func (u replUI) Say(l string)    { u.a.dimln(l) }
func (u replUI) Writing() func() { return ui.Spinner(u.a.Term, func() string { return "writing…" }) }

// DiffConfirmer is a Pickers that shows a /code diff itself (in its own
// pane) and asks whether to apply it.
type DiffConfirmer interface {
	ConfirmDiff(diff string) (bool, error)
}

func (u replUI) ConfirmDiff(diff string) (bool, error) {
	if d, ok := u.a.Pickers.(DiffConfirmer); ok {
		return d.ConfirmDiff(diff)
	}
	for _, l := range ui.DiffLines(u.a.Term, diff) {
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
	restored, err := code.Undo(ws, a.journal(), func(changed []string) (bool, error) {
		return a.Pickers.Confirm(strings.Join(changed, ", ") + " changed since /code wrote it; undo anyway?")
	})
	switch {
	case errors.Is(err, code.ErrNothingToUndo):
		a.dimln(err.Error())
		return nil
	case err != nil:
		return err
	case restored != nil:
		a.okln("restored " + strings.Join(restored, ", "))
	}
	return nil
}

// CompleteFile completes a plain path (for /view) against the working
// directory; folders end in "/".
func (a *App) CompleteFile(word string) []string {
	var out []string
	for _, p := range a.completePath("@" + word) {
		out = append(out, strings.TrimPrefix(p, "@"))
	}
	return out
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
		if n == code.OffLimits || (strings.HasPrefix(n, ".") && !strings.HasPrefix(prefix, ".")) || !strings.HasPrefix(n, prefix) {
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
