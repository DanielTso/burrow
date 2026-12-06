package code

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"burrow/internal/dmr"
	"burrow/internal/store"
)

type reply struct {
	content string
	usage   dmr.Usage
	delay   time.Duration // wait before answering, like a real model
	hang    bool          // send nothing until ctx is done
}

type fakeChat struct {
	mu      sync.Mutex
	replies []reply
	got     [][]dmr.Message
}

func (f *fakeChat) Stream(ctx context.Context, r dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	f.mu.Lock()
	f.got = append(f.got, append([]dmr.Message(nil), r.Messages...))
	n := len(f.got)
	f.mu.Unlock()
	if n > len(f.replies) {
		return dmr.Usage{}, nil // an empty reply; tests that get here fail on Requests
	}
	rp := f.replies[n-1]
	if rp.hang {
		<-ctx.Done()
		return dmr.Usage{}, ctx.Err()
	}
	if rp.delay > 0 {
		time.Sleep(rp.delay)
	}
	on(dmr.Delta{Content: rp.content})
	return rp.usage, nil
}

func (f *fakeChat) requests() [][]dmr.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got
}

type confirm struct {
	ok    bool
	err   error
	after func() // runs when the confirm is answered
}

type fakeUI struct {
	mu       sync.Mutex
	confirms []confirm
	diffs    []string
	lines    []string
}

func (u *fakeUI) Status(l string)        { u.mu.Lock(); u.lines = append(u.lines, l); u.mu.Unlock() }
func (u *fakeUI) Say(l string)           { u.mu.Lock(); u.lines = append(u.lines, l); u.mu.Unlock() }
func (u *fakeUI) Writing() (stop func()) { return func() {} }
func (u *fakeUI) ConfirmDiff(d string) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.diffs = append(u.diffs, d)
	c := confirm{ok: true}
	if len(u.diffs) <= len(u.confirms) {
		c = u.confirms[len(u.diffs)-1]
	}
	if c.after != nil {
		c.after()
	}
	return c.ok, c.err
}

// stepLog is an in-memory store that also keeps every saved step, so tests
// can see the steps that weren't applied.
type stepLog struct {
	*store.Store
	steps []store.CodeStep
}

func (l *stepLog) SaveStep(st store.CodeStep) (int64, error) {
	l.steps = append(l.steps, st)
	return l.Store.SaveStep(st)
}

type rig struct {
	r   *Runner
	fc  *fakeChat
	ui  *fakeUI
	j   *stepLog
	dir string
}

func newRig(t *testing.T, files map[string]string, check []string, replies ...reply) *rig {
	t.Helper()
	if len(check) > 0 {
		needTools(t, check[0])
	}
	dir := t.TempDir()
	for p, c := range files {
		writeFile(t, filepath.Join(dir, p), c, 0o644)
	}
	ws := openWS(t, dir)
	st, err := store.Open(":memory:")
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	fc, ui, j := &fakeChat{replies: replies}, &fakeUI{}, &stepLog{Store: st}
	return &rig{r: &Runner{Chat: fc, Model: "docker.io/ai/qwen3:4b-instruct-2507", Window: 32768, WS: ws, Check: check, Journal: j, UI: ui},
		fc: fc, ui: ui, j: j, dir: dir}
}

func (g *rig) read(t *testing.T, p string) string {
	b, err := os.ReadFile(filepath.Join(g.dir, p))
	require(t, err == nil, err)
	return string(b)
}

func edit(path, search, replace string) string {
	return path + "\n<<<<<<< SEARCH\n" + search + "=======\n" + replace + ">>>>>>> REPLACE\n"
}

const orig = "package f\n\nfunc F() int {\n\treturn 1\n}\n"

func TestRunHappyPath(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, []string{"true"},
		reply{content: "Fix:\n" + edit("f.go", "\treturn 1\n", "\treturn 2\n"), usage: dmr.Usage{PromptTokens: 2400, CachedTokens: 0}})
	res, err := g.r.Run(context.Background(), "return 2", []string{"f.go"})
	require(t, err == nil, err)
	require(t, res.Applied && res.Requests == 1 && res.Stop == "" && res.CheckOK != nil && *res.CheckOK, res)
	require(t, g.read(t, "f.go") == strings.Replace(orig, "return 1", "return 2", 1), g.read(t, "f.go"))
	st, ok, _ := g.j.LastApplied(g.dir)
	require(t, ok && len(st.Files) == 1 && st.Files[0].Before == orig && st.Files[0].AfterSHA == SHA(g.read(t, "f.go")), st)
	require(t, strings.HasPrefix(res.Summary(g.r.Check), "applied · true ok · 0s · 2.4k in (0 cached)"), res.Summary(g.r.Check))
	require(t, len(g.ui.diffs) == 1 && strings.Contains(g.ui.diffs[0], "-\treturn 1\n+\treturn 2\n"), g.ui.diffs)
}

func TestRunNoBlocksRetriesOnce(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil,
		reply{content: "I would change the return value."},
		reply{content: edit("f.go", "\treturn 1\n", "\treturn 2\n")})
	res, err := g.r.Run(context.Background(), "return 2", []string{"f.go"})
	require(t, err == nil && res.Applied && res.Requests == 2, res, err)
	rq := g.fc.requests()
	require(t, len(rq[1]) == 4 && reflect.DeepEqual(rq[1][:2], rq[0][:2]), rq[1])
	require(t, rq[1][2].Role == "assistant" && rq[1][3].Content == NoBlocksMessage, rq[1])
}

func TestRunNoBlocksTwiceStops(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil, reply{content: "no"}, reply{content: "still no"})
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && !res.Applied && res.Requests == 2 && res.Stop == "the model didn't reply with edits", res, err)
}

func TestRunMissRetrySendsClosest(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil,
		reply{content: edit("f.go", "func F() int {\n\treturn one\n", "func F() int {\n\treturn 2\n")},
		reply{content: edit("f.go", "func F() int {\n\treturn 1\n", "func F() int {\n\treturn 2\n")})
	res, err := g.r.Run(context.Background(), "return 2", []string{"f.go"})
	require(t, err == nil && res.Applied && res.Requests == 2, res, err)
	rq := g.fc.requests()
	lastMsg := rq[1][len(rq[1])-1].Content
	require(t, strings.Contains(lastMsg, "\treturn 1") && strings.Contains(lastMsg, "no match"), lastMsg)
}

func TestRunMissGivesUpAfterTwo(t *testing.T) {
	miss := func(n string) reply { return reply{content: edit("f.go", "\treturn "+n+"\n", "\treturn 2\n")} }
	g := newRig(t, map[string]string{"f.go": orig}, nil, miss("a"), miss("b"), miss("c"), miss("d"))
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && res.Requests == 3 && strings.Contains(res.Stop, "didn't match") && !res.Applied, res, err)
	require(t, g.read(t, "f.go") == orig)
}

func TestRunDiscardWritesNothing(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil, reply{content: edit("f.go", "\treturn 1\n", "\treturn 2\n")})
	g.ui.confirms = []confirm{{ok: false}}
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && !res.Applied && res.Stop == "discarded" && res.Summary(nil) == "discarded · 0s", res, err)
	require(t, g.read(t, "f.go") == orig)
	_, ok, _ := g.j.LastApplied(g.dir)
	require(t, !ok)
	require(t, len(g.j.steps) == 1 && !g.j.steps[0].Applied, g.j.steps)
}

func TestCancelAtConfirmWritesNothing(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil, reply{content: edit("f.go", "\treturn 1\n", "\treturn 2\n")})
	g.ui.confirms = []confirm{{err: context.Canceled}}
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && !res.Applied && res.Stop == "cancelled", res, err)
	require(t, g.read(t, "f.go") == orig)
	require(t, len(g.j.steps) == 1, "the step is recorded as not applied")
}

// value.txt starts as "v=0"; the check prints the file and passes only on v=2.
var markerCheck = []string{"sh", "-c", "cat value.txt; grep -q v=2 value.txt"}

func TestRunRepairIsFreshRequest(t *testing.T) {
	g := newRig(t, map[string]string{"value.txt": "v=0\n"}, markerCheck,
		reply{content: edit("value.txt", "v=0\n", "v=1\n"), delay: 50 * time.Millisecond},
		reply{content: edit("value.txt", "v=1\n", "v=2\n")})
	res, err := g.r.Run(context.Background(), "make the check pass", []string{"value.txt"})
	require(t, err == nil && res.Applied && res.Requests == 2 && *res.CheckOK, res, err)
	rq := g.fc.requests()
	require(t, len(rq[1]) == 2 && rq[1][0].Role == "system", rq[1])
	u := rq[1][1].Content
	require(t, strings.Contains(u, "v=1\n") && !strings.Contains(u, "v=0\n```") && strings.Contains(u, "Your edit was applied. The check failed:"), u)
	require(t, len(g.j.steps) == 2 && g.read(t, "value.txt") == "v=2\n")
}

func TestRunAlreadyFailingCheckStops(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, []string{"sh", "-c", "echo broken elsewhere; exit 1"},
		reply{content: edit("f.go", "\treturn 1\n", "\treturn 2\n"), delay: 300 * time.Millisecond})
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && res.Applied && res.Requests == 1, res, err)
	require(t, res.Stop == "the check was already failing before this edit; not attempting repairs", res.Stop)
}

func TestRunRepeatStops(t *testing.T) {
	same := reply{content: edit("value.txt", "v=0\n", "v=1\n")}
	g := newRig(t, map[string]string{"value.txt": "v=0\n"}, []string{"sh", "-c", "date +%N; exit 1"}, same, same)
	res, err := g.r.Run(context.Background(), "x", []string{"value.txt"})
	require(t, err == nil && res.Requests == 2 && strings.Contains(res.Stop, "repeated"), res, err)
}

func TestRunRequestBudget(t *testing.T) {
	miss := reply{content: edit("value.txt", "nope\n", "x\n")}
	g := newRig(t, map[string]string{"value.txt": "v=0\n"}, []string{"sh", "-c", "date +%N; exit 1"},
		miss, reply{content: edit("value.txt", "v=0\n", "v=1\n")},
		reply{content: edit("value.txt", "nope2\n", "x\n")}, reply{content: edit("value.txt", "v=1\n", "v=3\n")},
		reply{content: edit("value.txt", "nope3\n", "x\n")}, reply{content: edit("value.txt", "v=3\n", "v=4\n")})
	res, err := g.r.Run(context.Background(), "x", []string{"value.txt"})
	require(t, err == nil && res.Requests == 5 && res.Stop == "stopped after 5 model requests", res, err)
	require(t, len(g.fc.requests()) == 5)
}

func TestRunStallTimeout(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil, reply{hang: true})
	g.r.Stall = 100 * time.Millisecond
	start := time.Now()
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && res.Stop == "no tokens for 100ms; stopped" && time.Since(start) < time.Second, res, err)
}

func TestRunRefusesBigFile(t *testing.T) {
	g := newRig(t, map[string]string{"big.go": strings.Repeat("x", 13000)}, nil)
	_, err := g.r.Run(context.Background(), "x", []string{"big.go"})
	require(t, err != nil && strings.Contains(err.Error(), "big.go is ~4.3k tokens; /code handles files up to ~4k. Split it or name a smaller file."), err)
	require(t, len(g.fc.requests()) == 0)
}

func TestRunRefusesWhenWindowTooSmall(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": strings.Repeat("y", 2000)}, nil)
	g.r.Window = 1500
	_, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err != nil && strings.Contains(err.Error(), "context is 1500"), err)
	require(t, len(g.fc.requests()) == 0)
}

func TestRunPathErrors(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil)
	_, err := g.r.Run(context.Background(), "x", nil)
	require(t, err != nil)
	_, err = g.r.Run(context.Background(), "x", []string{"f.go", "f.go", "f.go", "f.go"})
	require(t, err != nil && strings.Contains(err.Error(), "up to 3"), err)
	_, err = g.r.Run(context.Background(), "x", []string{"missing.go"})
	require(t, err != nil && strings.Contains(err.Error(), "no such file"), err)
}

func TestCancelDuringCheckKeepsUndo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := newRig(t, map[string]string{"f.go": orig}, []string{"sleep", "30"}, reply{content: edit("f.go", "\treturn 1\n", "\treturn 2\n")})
	g.ui.confirms = []confirm{{ok: true, after: func() { time.AfterFunc(200*time.Millisecond, cancel) }}}
	start := time.Now()
	res, err := g.r.Run(ctx, "x", []string{"f.go"})
	require(t, err == nil && res.Applied && res.Stop == "check cancelled" && time.Since(start) < 5*time.Second, res, err)
	require(t, g.read(t, "f.go") != orig)
	_, ok, _ := g.j.LastApplied(g.dir)
	require(t, ok, "undo must still work")
}

func TestRunTwoFiles(t *testing.T) {
	g := newRig(t, map[string]string{"a.go": "package a\nvar A = 1\n", "b.go": "package b\nvar B = 1\n"}, nil,
		reply{content: edit("a.go", "var A = 1\n", "var A = 2\n") + "\n" + edit("b.go", "var B = 1\n", "var B = 2\n")})
	res, err := g.r.Run(context.Background(), "x", []string{"a.go", "b.go"})
	require(t, err == nil && res.Applied && len(res.Changed) == 2, res, err)
	require(t, len(g.ui.diffs) == 1 && strings.Contains(g.ui.diffs[0], "a/a.go") && strings.Contains(g.ui.diffs[0], "a/b.go"), g.ui.diffs)
	st, ok, _ := g.j.LastApplied(g.dir)
	require(t, ok && len(st.Files) == 2, st)
}

func TestRunNoChangeStops(t *testing.T) {
	g := newRig(t, map[string]string{"f.go": orig}, nil, reply{content: edit("f.go", "\treturn 1\n", "\treturn 1\n")})
	res, err := g.r.Run(context.Background(), "x", []string{"f.go"})
	require(t, err == nil && !res.Applied && res.Requests == 1 && res.Stop == "the edits change nothing", res, err)
	require(t, len(g.ui.diffs) == 0 && len(g.j.steps) == 0, g.ui.diffs)
}

func TestRunRepairsRunOut(t *testing.T) {
	g := newRig(t, map[string]string{"value.txt": "v=0\n"}, []string{"sh", "-c", "date +%N; exit 1"},
		reply{content: edit("value.txt", "v=0\n", "v=1\n")},
		reply{content: edit("value.txt", "v=1\n", "v=2\n")},
		reply{content: edit("value.txt", "v=2\n", "v=3\n")})
	res, err := g.r.Run(context.Background(), "x", []string{"value.txt"})
	require(t, err == nil && res.Applied && res.Requests == 3 && res.Stop == "the check still fails after 2 repairs", res, err)
	require(t, res.CheckOK != nil && !*res.CheckOK && g.read(t, "value.txt") == "v=3\n", res)
	steps := g.j.steps
	require(t, len(steps) == 3 && steps[2].Applied && steps[2].Files[0].Before == "v=2\n", steps)
}
