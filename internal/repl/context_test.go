package repl

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"

	"burrow/internal/config"
	"burrow/internal/dmr"
)

func TestStartDoesNotOverrideRunnerContext(t *testing.T) {
	f := &fakeRunner{ctxSize: 32768}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	require(t, len(f.postList()) == 0, f.postList())
	require(t, a.Sess.Caps.Context == 32768, a.Sess.Caps.Context)
}

func TestStartConfiguresExplicitContext(t *testing.T) {
	f := &fakeRunner{ctxSize: 32768}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, func(c *config.Config) { c.Context = 16384 })
	p := f.postList()
	require(t, len(p) == 1 && strings.Contains(p[0], `"context-size":16384`), p)
	require(t, a.Sess.Caps.Context == 16384, a.Sess.Caps.Context)
}

func TestStartExplicitContextAlreadySetNoPost(t *testing.T) {
	f := &fakeRunner{ctxSize: 16384}
	newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, func(c *config.Config) { c.Context = 16384 })
	require(t, len(f.postList()) == 0, f.postList())
}

func TestEffortKeepsDiscoveredContext(t *testing.T) {
	f := &fakeRunner{ctxSize: 32768}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b", f, nil)
	_, _, err := Dispatch(context.Background(), a, "/effort low")
	p := f.postList()
	require(t, err == nil && len(p) == 1, err, p)
	require(t, strings.Contains(p[0], `"context-size":32768`) && strings.Contains(p[0], `"reasoning-budget":512`), p[0])
}

// Model Runner has no context and llama.cpp would fill the GPU with its
// cache, so burrow sets the 8k fallback.
func TestStartSetsContextWhenRunnerHasNone(t *testing.T) {
	f := &fakeRunner{}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	p := f.postList()
	require(t, len(p) == 1 && strings.Contains(p[0], `"context-size":8192`), p)
	require(t, a.Sess.Caps.Context == 8192 && out.Len() == 0, a.Sess.Caps.Context, out.String())
	_, _, err := Dispatch(context.Background(), a, "/new")
	require(t, err == nil && len(f.postList()) == 1, "set once per run", err, f.postList())
}

// If the fallback couldn't be set (the model was busy), /effort still asks
// before reloading the model at 8k.
func TestEffortAsksBeforeReloadAt8k(t *testing.T) {
	f := &fakeRunner{busy: true}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b", f, nil)
	require(t, len(f.postList()) == 1 && f.unloads == 0, f.postList(), f.unloads)
	_, _, err := Dispatch(context.Background(), a, "/effort low") // fakePickers.confirm is false
	require(t, err == nil && len(f.postList()) == 1, err, f.postList())
	a.Pickers.(*fakePickers).confirm = true
	_, _, err = Dispatch(context.Background(), a, "/effort high")
	p := f.postList()
	require(t, err == nil && len(p) == 3 && strings.Contains(p[2], `"context-size":8192`), err, p)
}

func TestStartBusyDoesNotUnload(t *testing.T) {
	f := &fakeRunner{ctxSize: 32768, busy: true}
	_, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, func(c *config.Config) { c.Context = 16384 })
	require(t, f.unloads == 0, f.unloads)
	require(t, strings.Contains(out.String(), "smollm2 is busy (another app is using it) — burrow will use its current settings"), out.String())
}

func TestEffortBusyAnnouncesReload(t *testing.T) {
	f := &fakeRunner{ctxSize: 32768}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b", f, nil)
	f.mu.Lock()
	f.busy = true
	f.mu.Unlock()
	_, _, err := Dispatch(context.Background(), a, "/effort low")
	require(t, err == nil && f.unloads == 1 && len(f.postList()) == 2, err, f.unloads, f.postList())
	require(t, strings.Contains(out.String(), "reloading qwen3:4b to apply effort…"), out.String())
}

func TestDiscoveryMissingIsQuiet(t *testing.T) {
	f := &fakeRunner{getStatus: 404}
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, nil)
	require(t, out.Len() == 0 && a.Sess.Caps.Context == 8192, out.String(), a.Sess.Caps.Context)
	p := f.postList()
	require(t, len(p) == 1 && strings.Contains(p[0], `"context-size":8192`), p)
}

// blockChat never answers until its request is cancelled.
type blockChat struct{}

func (blockChat) Stream(ctx context.Context, _ dmr.ChatRequest, _ func(dmr.Delta)) (dmr.Usage, error) {
	<-ctx.Done()
	return dmr.Usage{}, ctx.Err()
}

func TestEndSessionCtrlCSkips(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b", &fakeRunner{}, nil)
	a.Chat = blockChat{}
	a.Sess.UserTurns = 3
	a.Sess.History = []dmr.Message{{Role: "user", Content: "I use Fedora"}, {Role: "assistant", Content: "ok"}}
	done := make(chan error, 1)
	go func() { done <- EndSession(context.Background(), a) }()
	time.Sleep(200 * time.Millisecond)
	syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	select {
	case err := <-done:
		require(t, err == nil && strings.Contains(out.String(), "(skipped)"), err, out.String())
	case <-time.After(2 * time.Second):
		t.Fatal("Ctrl-C did not skip reflection")
	}
}

// thinkChat streams reasoning slowly, then an answer.
type thinkChat struct{}

func (thinkChat) Stream(_ context.Context, _ dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	for i := 0; i < 20; i++ {
		on(dmr.Delta{Reasoning: "hm "})
		time.Sleep(5 * time.Millisecond)
	}
	on(dmr.Delta{Content: "done\n"})
	return dmr.Usage{}, nil
}

// Run with -race: the spinner reads the turn's state while deltas update it.
func TestRichTurnNoRace(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b", &fakeRunner{}, nil)
	a.Chat = thinkChat{}
	require(t, a.StartSession(context.Background(), "ai/qwen3:4b", false) == nil) // picks up a.Chat
	a.Term.Rich = true
	a.turn(context.Background(), "think about it")
	require(t, strings.Contains(out.String(), "done"), out.String())
}

func TestExportBeforeFirstMessage(t *testing.T) {
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", &fakeRunner{}, nil)
	_, _, err := Dispatch(context.Background(), a, "/export")
	require(t, err != nil && err.Error() == "nothing to export yet", err)
}

// Final review I2: the save warning is printed after the answer's redraw,
// so the redraw can't erase it.
func TestSaveWarningSurvivesRichRedraw(t *testing.T) {
	a, out := newAppWith(t, &fakeChat{replies: []string{"line one\nline two\n\nline three\n"}}, "ai/smollm2", &fakeRunner{}, nil)
	a.Term.Rich, a.Term.Style = true, "dark"
	a.Store.Close()
	a.turn(context.Background(), "hi")
	o := out.String()
	require(t, strings.LastIndex(o, "couldn't save") > strings.LastIndex(o, "\x1b[J"), o)
}

// Final review I3: the window burrow fell back to on a busy model is kept
// for later sessions in the same run.
func TestBusyFallbackKeptAcrossSessions(t *testing.T) {
	f := &fakeRunner{ctxSize: 8192, busy: true}
	a, _ := newAppWith(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2", f, func(c *config.Config) { c.Context = 32768 })
	require(t, a.Sess.Caps.Context == 8192, a.Sess.Caps.Context)
	_, _, err := Dispatch(context.Background(), a, "/new")
	require(t, err == nil && a.Sess.Caps.Context == 8192 && len(f.postList()) == 1, err, a.Sess.Caps.Context, f.postList())
}
