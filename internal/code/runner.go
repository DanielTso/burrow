package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	Say(line string)                       // a one-line result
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

const (
	maxFileTokens = 4000
	maxPaths      = 3
	maxMissRetry  = 2
	maxRepairs    = 2
	maxRequests   = 5
	replyTokens   = 700
)

var errStall = errors.New("stalled")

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
	task  string
	paths []string          // in the order given
	cur   map[string]string // current content of each file
	res   Result
	seen  [][]Block // every edit set the model has sent
	base  *baseline
	// tokens for the step being built (reset after each journal save)
	stepPrompt, stepCached, stepOut int
	before                          map[string]string // the last write's original contents
	stepStart                       time.Time
}

type baseline struct {
	cancel context.CancelFunc
	done   chan struct{}
	res    CheckResult
	ok     bool // finished before the first write, so it saw the original files
}

// Run does the task on the named files. It returns an error only for a
// refusal before any request, or a transport error; every other ending is
// in Result.Stop.
func (r *Runner) Run(ctx context.Context, taskText string, paths []string) (Result, error) {
	now := r.Now
	if now == nil {
		now = time.Now
	}
	start := now()
	t := &task{Runner: r, ctx: ctx, task: taskText, cur: map[string]string{}, stepStart: time.Now()}
	if err := t.load(paths); err != nil {
		return Result{}, err
	}
	if r.Check != nil {
		t.startBaseline()
		defer t.base.cancel()
	}
	err := t.loop()
	t.res.Elapsed = now().Sub(start)
	if err != nil {
		return t.res, err
	}
	secs := fmt.Sprintf("%ds", int(t.res.Elapsed.Round(time.Second)/time.Second))
	if t.res.Stop == "" {
		check := "no check"
		if r.Check != nil {
			check = strings.Join(r.Check, " ") + " ok"
		}
		r.UI.Say(fmt.Sprintf("✓ applied · %s · %s · %s in (%s cached)", check, secs, kTokens(t.res.PromptTokens), kTokens(t.res.CachedTokens)))
	} else {
		r.UI.Say(t.res.Stop + " · " + secs)
	}
	return t.res, nil
}

func (t *task) load(paths []string) error {
	switch {
	case len(paths) == 0:
		return errors.New("usage: /code <what to fix> @file [@file…]")
	case len(paths) > maxPaths:
		return fmt.Errorf("/code takes up to %d files", maxPaths)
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
		return fmt.Errorf("%s is ~%s tokens; /code handles files up to ~4k. Split it or name a smaller file.", name, kTokens(n))
	}
	if t.Window > 0 {
		need := chat.EstimateTokens(SystemPrompt+UserMessage(t.files(), t.task)) + replyTokens + 300 + 64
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
	if b == nil || b.ok {
		return
	}
	select {
	case <-b.done:
		b.ok = b.res.Err == nil
	default:
		b.cancel()
		<-b.done
	}
	t.base = &baseline{cancel: func() {}, done: b.done, res: b.res, ok: b.ok}
}

func (t *task) loop() error {
	conv := []dmr.Message{{Role: "user", Content: UserMessage(t.files(), t.task)}}
	repairs := 0
	for {
		blocks, raw, stop, err := t.getEdits(&conv)
		if err != nil || stop != "" {
			t.res.Stop = stop
			return err
		}
		changed := t.apply(blocks)
		if changed == nil {
			return nil // t.res.Stop is set
		}
		wrote, err := t.confirmAndWrite(changed, raw)
		if err != nil || !wrote {
			return err
		}
		if t.Check == nil {
			return nil
		}
		check, stop := t.runCheck()
		t.save(changed, raw, &check)
		if stop != "" {
			t.res.Stop = stop
			return nil
		}
		if check.OK {
			return nil
		}
		if repairs == maxRepairs {
			t.res.Stop = fmt.Sprintf("the check still fails after %d repairs", maxRepairs)
			return nil
		}
		repairs++
		conv = []dmr.Message{{Role: "user", Content: UserMessage(t.files(), t.task) + "\n\n" + RepairMessage(check.Output)}}
	}
}

// getEdits asks until it has blocks that apply to the files, within the
// no-blocks, miss and request limits.
func (t *task) getEdits(conv *[]dmr.Message) (blocks []Block, raw, stop string, err error) {
	noBlocksRetried, misses := false, 0
	var kept []Block // blocks that applied, while others are retried
	for {
		if t.res.Requests == maxRequests {
			return nil, "", fmt.Sprintf("stopped after %d model requests", maxRequests), nil
		}
		reply, stop, err := t.ask(*conv)
		if err != nil || stop != "" {
			return nil, "", stop, err
		}
		got := Parse(reply)
		if len(got) == 0 {
			if noBlocksRetried {
				return nil, "", "the model didn't reply with edits", nil
			}
			noBlocksRetried = true
			*conv = append(*conv, dmr.Message{Role: "assistant", Content: reply}, dmr.Message{Role: "user", Content: NoBlocksMessage})
			continue
		}
		for _, s := range t.seen {
			if SameEdits(s, got) {
				return nil, "", "the model repeated the same edit; stopped", nil
			}
		}
		t.seen = append(t.seen, got)
		all := append(slices.Clone(kept), got...)
		if _, ms := Apply(t.cur, all); len(ms) > 0 {
			if misses == maxMissRetry {
				return nil, "", fmt.Sprintf("edits didn't match the file (%d tries)", misses+1), nil
			}
			misses++
			kept = kept[:0]
			for _, b := range all {
				if !slices.ContainsFunc(ms, func(m Miss) bool { return m.Block == b }) {
					kept = append(kept, b)
				}
			}
			*conv = append(*conv, dmr.Message{Role: "assistant", Content: reply}, dmr.Message{Role: "user", Content: MissMessage(ms)})
			continue
		}
		return all, reply, "", nil
	}
}

// ask sends one request, stopping it when no token arrives for Stall.
func (t *task) ask(conv []dmr.Message) (string, string, error) {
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
	var stalled atomic.Bool
	timer := time.AfterFunc(stall, func() { stalled.Store(true); cancel(errStall) })
	defer timer.Stop()
	stop := t.UI.Writing()
	var mu sync.Mutex
	var b strings.Builder
	t.res.Requests++
	u, err := t.Chat.Stream(ctx, Request(t.Model, conv), func(d dmr.Delta) {
		timer.Reset(stall)
		mu.Lock()
		b.WriteString(d.Content)
		mu.Unlock()
	})
	stop()
	t.res.PromptTokens += u.PromptTokens
	t.res.CachedTokens += u.CachedTokens
	t.stepPrompt += u.PromptTokens
	t.stepCached += u.CachedTokens
	t.stepOut += u.CompletionTokens
	switch {
	case stalled.Load():
		d := stall.String()
		if stall%time.Second == 0 {
			d = fmt.Sprintf("%ds", int(stall/time.Second))
		}
		return "", "no tokens for " + d + "; stopped", nil
	case t.ctx.Err() != nil:
		return "", "cancelled", nil
	case err != nil:
		if t.res.Requests == 1 {
			return "", "", fmt.Errorf("%w — /model to pick another", err)
		}
		return "", "", err
	}
	mu.Lock()
	defer mu.Unlock()
	return b.String(), "", nil
}

// apply works out the new file contents; nil (with Stop set) if nothing changes.
func (t *task) apply(blocks []Block) map[string]string {
	changed, _ := Apply(t.cur, blocks)
	if len(changed) == 0 {
		t.res.Stop = "the edits change nothing"
		return nil
	}
	return changed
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

func (t *task) confirmAndWrite(changed map[string]string, raw string) (bool, error) {
	var diff strings.Builder
	for _, p := range t.changedPaths(changed) {
		diff.WriteString(Unified(p, t.cur[p], changed[p]))
	}
	ok, err := t.UI.ConfirmDiff(diff.String())
	if err != nil || t.ctx.Err() != nil || !ok {
		t.save(nil, raw, nil)
		t.res.Stop = "discarded"
		if err != nil || t.ctx.Err() != nil {
			t.res.Stop = "cancelled"
		}
		return false, nil
	}
	t.settleBaseline()
	var written []string
	for _, p := range t.changedPaths(changed) {
		if err := t.WS.WriteAtomic(p, changed[p]); err != nil {
			for _, w := range written {
				t.WS.WriteAtomic(w, t.cur[w])
			}
			t.res.Stop = "couldn't write " + p
			return false, fmt.Errorf("couldn't write %s: %w", p, err)
		}
		written = append(written, p)
	}
	t.before = map[string]string{}
	for _, p := range written {
		t.before[p] = t.cur[p]
		t.cur[p] = changed[p]
		if !slices.Contains(t.res.Changed, p) {
			t.res.Changed = append(t.res.Changed, p)
		}
	}
	t.res.Applied = true
	if t.Check == nil {
		t.save(changed, raw, nil)
	}
	return true, nil
}

// runCheck runs the check after a write; stop is set when the task ends here.
func (t *task) runCheck() (CheckResult, string) {
	t.UI.Status("checking: " + strings.Join(t.Check, " ") + "…")
	c := RunCheck(t.ctx, t.Check, t.WS.Dir())
	ok := c.OK
	t.res.CheckOK = &ok
	switch {
	case t.ctx.Err() != nil:
		t.res.CheckOK = nil
		return c, "check cancelled"
	case c.Err != nil:
		t.res.CheckOK = nil
		return c, "the check couldn't run: " + c.Err.Error()
	case c.OK:
		return c, ""
	}
	if b := t.base; b != nil && b.ok && !b.res.OK && strings.TrimSpace(b.res.Output) == strings.TrimSpace(c.Output) {
		return c, "the check was already failing before this edit; not attempting repairs"
	}
	return c, ""
}

// save journals one step: applied when changed is non-nil (the files just
// written), not applied otherwise.
func (t *task) save(changed map[string]string, raw string, check *CheckResult) {
	st := store.CodeStep{Dir: t.WS.Dir(), Task: t.task, Model: t.Model, Edits: raw,
		PromptTokens: t.stepPrompt, CachedTokens: t.stepCached, CompletionTokens: t.stepOut}
	if !t.stepStart.IsZero() {
		st.Millis = time.Since(t.stepStart).Milliseconds()
	}
	t.stepPrompt, t.stepCached, t.stepOut, t.stepStart = 0, 0, 0, time.Now()
	if changed != nil {
		st.Applied = true
		for _, p := range t.changedPaths(changed) {
			st.Files = append(st.Files, store.FileChange{Path: p, Before: t.before[p], AfterSHA: SHA(changed[p])})
		}
	}
	if check != nil && check.Err == nil && t.ctx.Err() == nil {
		ok := check.OK
		st.CheckOK, st.CheckOutput = &ok, check.Output
	}
	if _, err := t.Journal.SaveStep(st); err != nil {
		t.UI.Say("couldn't record this step for /undo: " + err.Error())
	}
}
