package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"burrow/internal/chat"
	"burrow/internal/dmr"
	"burrow/internal/store"
)

// UI is what the runner needs from the terminal.
type UI interface {
	Status(line string)                    // a dim progress line
	Writing() (stop func())                // the "writing…" spinner
	ConfirmDiff(diff string) (bool, error) // show the diff, ask apply? [y/n]
	Say(line string)                       // a one-line warning
}

// Runner does one /code task. Go drives the steps; the model only ever
// replies with edit blocks.
type Runner struct {
	Chat    chat.Chatter
	Model   string
	Window  int
	WS      *Workspace
	Check   []string // nil: no check
	Journal Journal
	UI      UI
	Stall   time.Duration    // 0: 90s
	Now     func() time.Time // nil: time.Now
}

// Result is how a task ended.
type Result struct {
	Applied                    bool
	Changed                    []string
	CheckOK                    *bool
	Stop                       string // why it stopped; "" on success
	Requests                   int
	PromptTokens, CachedTokens int
	Elapsed                    time.Duration
}

// MaxPaths is how many files one /code request may name.
const MaxPaths = 3

// Usage is /code's usage line.
const Usage = "usage: /code <what to fix> @file [@file…]"

const (
	maxFileTokens = 4000
	maxMissRetry  = 2
	maxRepairs    = 2
	maxRequests   = 5
	replyTokens   = 700
	missRoom      = 300 // feedback for one miss round, on top of the reply
	windowMargin  = 64  // the margin every request keeps below the window
)

// CheckArgs refuses a request that can't run, before anything is opened.
func CheckArgs(task string, paths []string) error {
	switch {
	case len(paths) > MaxPaths:
		return fmt.Errorf("/code takes up to %d files", MaxPaths)
	case len(paths) == 0 || task == "":
		return errors.New(Usage)
	}
	return nil
}

var errStall = errors.New("stalled")

// stopError ends a task without failing it; Run turns it into Result.Stop.
type stopError string

func (s stopError) Error() string { return string(s) }

func stopf(format string, a ...any) error { return stopError(fmt.Sprintf(format, a...)) }

func kTokens(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	s := fmt.Sprintf("%.1f", float64(n)/1000)
	return strings.TrimSuffix(s, ".0") + "k"
}

type task struct {
	*Runner
	ctx   context.Context
	now   func() time.Time
	task  string
	paths []string          // in the order given
	cur   map[string]string // current content of each file
	res   Result
	seen  [][]Block // every edit set the model has sent
	base  *baseline
	step  step // the journal entry being built
}

// step is what one journal entry records besides the edit itself.
type step struct {
	prompt, cached, out int
	start               time.Time
	before              map[string]string // the written files' original contents
}

type baseline struct {
	cancel  context.CancelFunc
	done    chan struct{}
	res     CheckResult
	ok      bool // finished before the first write, so it saw the original files
	settled bool
}

// Run does the task on the named files. It returns an error only for a
// refusal before any request, or a transport or write error; every other
// ending is in Result.Stop.
func (r *Runner) Run(ctx context.Context, taskText string, paths []string) (Result, error) {
	now := r.Now
	if now == nil {
		now = time.Now
	}
	start := now()
	t := &task{Runner: r, ctx: ctx, now: now, task: taskText, cur: map[string]string{}}
	if err := t.load(paths); err != nil {
		return Result{}, err
	}
	if r.Check != nil {
		t.startBaseline()
		defer t.base.cancel()
	}
	err := t.loop()
	t.res.Elapsed = now().Sub(start)
	if s, ok := errors.AsType[stopError](err); ok {
		t.res.Stop, err = string(s), nil
	}
	return t.res, err
}

// Summary is how the task ended, in one line for the owner. check is the
// check the runner was given.
func (res Result) Summary(check []string) string {
	secs := fmt.Sprintf("%ds", int(res.Elapsed.Round(time.Second)/time.Second))
	if res.Stop != "" {
		return res.Stop + " · " + secs
	}
	c := "no check"
	if check != nil {
		c = strings.Join(check, " ") + " ok"
	}
	return fmt.Sprintf("applied · %s · %s · %s in (%s cached)", c, secs, kTokens(res.PromptTokens), kTokens(res.CachedTokens))
}

func (t *task) load(paths []string) error {
	if err := CheckArgs(t.task, paths); err != nil {
		return err
	}
	total, biggest, biggestN := 0, "", -1
	for _, p := range paths {
		rel, err := t.WS.Rel(p)
		if err != nil {
			return err
		}
		if _, dup := t.cur[rel]; dup {
			continue
		}
		c, err := t.WS.Read(rel)
		if err != nil {
			return err
		}
		t.paths, t.cur[rel] = append(t.paths, rel), c
		n := chat.EstimateTokens(c)
		total += n
		if n > biggestN {
			biggest, biggestN = rel, n
		}
	}
	if total > maxFileTokens {
		name, n := biggest, biggestN
		if len(t.paths) > 1 && biggestN <= maxFileTokens {
			name, n = strings.Join(t.paths, " + "), total
		}
		return fmt.Errorf("%s is ~%s tokens; /code handles files up to ~%s. Split it or name a smaller file.", name, kTokens(n), kTokens(maxFileTokens))
	}
	if t.Window > 0 {
		need := chat.EstimateTokens(SystemPrompt+UserMessage(t.files(), t.task)) + replyTokens + missRoom + windowMargin
		if need > t.Window {
			return fmt.Errorf("this needs ~%s tokens; %s's context is %d", kTokens(need), chat.ShortName(t.Model), t.Window)
		}
	}
	return nil
}

func (t *task) files() []File {
	fs := make([]File, len(t.paths))
	for i, p := range t.paths {
		fs[i] = File{Path: p, Content: t.cur[p]}
	}
	return fs
}

// startBaseline runs the check on the untouched files while the model works.
func (t *task) startBaseline() {
	ctx, cancel := context.WithCancel(t.ctx)
	b := &baseline{cancel: cancel, done: make(chan struct{})}
	t.base = b
	go func() {
		defer close(b.done)
		b.res = RunCheck(ctx, t.Check, t.WS.Dir())
	}()
}

// settleBaseline is called just before the first write: a baseline still
// running would see the edited files, so it is stopped and left unknown.
func (t *task) settleBaseline() {
	b := t.base
	if b == nil || b.settled {
		return
	}
	select {
	case <-b.done:
		b.ok = b.res.Err == nil
	default:
		b.cancel()
		<-b.done
	}
	b.settled = true
}

// loop runs edit rounds: get edits, confirm, write, check, and repair while
// the check fails. Each round that reaches the confirm is journalled once.
func (t *task) loop() error {
	prompt := UserMessage(t.files(), t.task)
	for repairs := 0; ; repairs++ {
		t.step = step{start: t.now()}
		changed, raw, err := t.getEdits(prompt)
		if err != nil {
			return err
		}
		if err := t.confirm(changed); err != nil {
			t.save(nil, raw, nil)
			return err
		}
		if err := t.write(changed); err != nil {
			return err
		}
		if t.Check == nil {
			t.save(changed, raw, nil)
			return nil
		}
		check, err := t.runCheck()
		t.save(changed, raw, &check)
		if err != nil || check.OK {
			return err
		}
		if repairs == maxRepairs {
			return stopf("the check still fails after %d repairs", maxRepairs)
		}
		prompt = UserMessage(t.files(), t.task) + "\n\n" + RepairMessage(check.Output)
	}
}

// getEdits asks until the model's blocks apply to the files, within the
// no-blocks, miss and request limits, and returns the new file contents.
func (t *task) getEdits(prompt string) (map[string]string, string, error) {
	conv := []dmr.Message{{Role: "user", Content: prompt}}
	noBlocksRetried, misses := false, 0
	var kept []Block // blocks that applied, while others are retried
	for {
		if t.res.Requests == maxRequests {
			return nil, "", stopf("stopped after %d model requests", maxRequests)
		}
		reply, err := t.ask(conv)
		if err != nil {
			return nil, "", err
		}
		got := Parse(reply)
		if len(got) == 0 {
			if noBlocksRetried {
				return nil, "", stopError("the model didn't reply with edits")
			}
			noBlocksRetried = true
			conv = append(conv, dmr.Message{Role: "assistant", Content: reply}, dmr.Message{Role: "user", Content: NoBlocksMessage})
			continue
		}
		for _, s := range t.seen {
			if SameEdits(s, got) {
				return nil, "", stopError("the model repeated the same edit; stopped")
			}
		}
		t.seen = append(t.seen, got)
		all := append(slices.Clone(kept), got...)
		changed, ms := Apply(t.cur, all)
		if len(ms) == 0 {
			if len(changed) == 0 {
				return nil, "", stopError("the edits change nothing")
			}
			return changed, reply, nil
		}
		if misses == maxMissRetry {
			return nil, "", stopf("edits didn't match the file (%d tries)", misses+1)
		}
		misses++
		kept = kept[:0]
		for _, b := range all {
			if !slices.ContainsFunc(ms, func(m Miss) bool { return m.Block == b }) {
				kept = append(kept, b)
			}
		}
		conv = append(conv, dmr.Message{Role: "assistant", Content: reply}, dmr.Message{Role: "user", Content: MissMessage(ms)})
	}
}

// ask sends one request, stopping it when no token arrives for Stall.
func (t *task) ask(conv []dmr.Message) (string, error) {
	stall := t.Stall
	if stall == 0 {
		stall = 90 * time.Second
	}
	in := chat.EstimateTokens(SystemPrompt)
	for _, m := range conv {
		in += chat.EstimateTokens(m.Content)
	}
	first := t.paths[0]
	t.UI.Status(fmt.Sprintf("%s · %s (%d lines) · ~%s in · writing…", chat.ShortName(t.Model), first,
		strings.Count(t.cur[first], "\n"), kTokens(in)))

	ctx, cancel := context.WithCancelCause(t.ctx)
	defer cancel(nil)
	timer := time.AfterFunc(stall, func() { cancel(errStall) })
	stop := t.UI.Writing()
	var b strings.Builder
	t.res.Requests++
	u, err := t.Chat.Stream(ctx, Request(t.Model, conv), func(d dmr.Delta) { // called on this goroutine
		timer.Reset(stall)
		b.WriteString(d.Content)
	})
	timer.Stop()
	stop()
	t.res.PromptTokens += u.PromptTokens
	t.res.CachedTokens += u.CachedTokens
	t.step.prompt += u.PromptTokens
	t.step.cached += u.CachedTokens
	t.step.out += u.CompletionTokens
	switch {
	case errors.Is(context.Cause(ctx), errStall):
		d := stall.String()
		if stall%time.Second == 0 {
			d = fmt.Sprintf("%ds", int(stall/time.Second))
		}
		return "", stopError("no tokens for " + d + "; stopped")
	case t.ctx.Err() != nil:
		return "", stopError("cancelled")
	case err != nil:
		if t.res.Requests == 1 {
			return "", fmt.Errorf("%w — /model to pick another", err)
		}
		return "", err
	}
	return b.String(), nil
}

func (t *task) changedPaths(changed map[string]string) []string {
	var ps []string
	for _, p := range t.paths {
		if _, ok := changed[p]; ok {
			ps = append(ps, p)
		}
	}
	return ps
}

// confirm shows the diff and asks; a no or a cancel ends the task.
func (t *task) confirm(changed map[string]string) error {
	var diff strings.Builder
	for _, p := range t.changedPaths(changed) {
		diff.WriteString(Unified(p, t.cur[p], changed[p]))
	}
	ok, err := t.UI.ConfirmDiff(diff.String())
	switch {
	case err != nil || t.ctx.Err() != nil:
		return stopError("cancelled")
	case !ok:
		return stopError("discarded")
	}
	return nil
}

// write replaces the changed files, all or none.
func (t *task) write(changed map[string]string) error {
	t.settleBaseline()
	paths := t.changedPaths(changed)
	files := make([]File, len(paths))
	for i, p := range paths {
		files[i] = File{Path: p, Content: changed[p]}
	}
	if err := t.WS.WriteAll(files); err != nil {
		return fmt.Errorf("couldn't write %w", err)
	}
	t.step.before = map[string]string{}
	for _, p := range paths {
		t.step.before[p] = t.cur[p]
		t.cur[p] = changed[p]
		if !slices.Contains(t.res.Changed, p) {
			t.res.Changed = append(t.res.Changed, p)
		}
	}
	t.res.Applied = true
	return nil
}

// runCheck runs the check after a write; a stopError means the task ends here.
func (t *task) runCheck() (CheckResult, error) {
	t.UI.Status("checking: " + strings.Join(t.Check, " ") + "…")
	c := RunCheck(t.ctx, t.Check, t.WS.Dir())
	t.res.CheckOK = c.Verdict()
	switch {
	case c.Err != nil && t.ctx.Err() != nil:
		return c, stopError("check cancelled")
	case c.Err != nil:
		return c, stopError("the check couldn't run: " + c.Err.Error())
	case c.OK:
		return c, nil
	}
	if b := t.base; b != nil && b.ok && !b.res.OK && strings.TrimSpace(b.res.Output) == strings.TrimSpace(c.Output) {
		return c, stopError("the check was already failing before this edit; not attempting repairs")
	}
	return c, nil
}

// save journals the current step: applied when changed is non-nil (the
// files just written), not applied otherwise.
func (t *task) save(changed map[string]string, raw string, check *CheckResult) {
	st := store.CodeStep{Dir: t.WS.Dir(), Task: t.task, Model: t.Model, Edits: raw,
		PromptTokens: t.step.prompt, CachedTokens: t.step.cached, CompletionTokens: t.step.out,
		Millis: t.now().Sub(t.step.start).Milliseconds()}
	if changed != nil {
		st.Applied = true
		for _, p := range t.changedPaths(changed) {
			st.Files = append(st.Files, store.FileChange{Path: p, Before: t.step.before[p], AfterSHA: SHA(changed[p])})
		}
	}
	if check != nil {
		if st.CheckOK = check.Verdict(); st.CheckOK != nil {
			st.CheckOutput = check.Output
		}
	}
	if _, err := t.Journal.SaveStep(st); err != nil {
		t.UI.Say("couldn't record this step for /undo: " + err.Error())
	}
}
