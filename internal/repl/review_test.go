package repl

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"burrow/internal/dmr"
)

// Final review I1: refs are matched without regard to case.
func TestResolveModelCaseInsensitive(t *testing.T) {
	a, _, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	m, err := a.resolveModel("ai/qwen3:4b")
	require(t, err == nil && m.ID == "ai/qwen3:4b", m, err)
	m, err = a.resolveModel("AI/Mistral")
	require(t, err == nil && m.ID == "ai/mistral:latest", m, err)
}

// busyDMR answers 409 to _configure until the model is unloaded.
type busyDMR struct {
	mu                sync.Mutex
	loaded            bool
	unloads, configOK int
	failAll           bool
}

func (b *busyDMR) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		switch r.URL.Path {
		case "/engines/unload":
			b.loaded = false
			b.unloads++
			io.WriteString(w, `{"unloaded_runners":1}`)
		case "/engines/_configure":
			switch {
			case b.failAll:
				http.Error(w, "boom", http.StatusInternalServerError)
			case b.loaded:
				http.Error(w, "runner already active", http.StatusConflict)
			default:
				b.configOK++
				w.WriteHeader(http.StatusAccepted)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Declined item, confirmed against this machine's DMR: /effort on a loaded
// thinking model must unload it so the new budget actually applies.
func TestEffortReloadsWhenRunnerActive(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b")
	b := &busyDMR{loaded: true}
	a.DMR = dmr.New(b.server(t).URL)
	a.Pickers.(*fakePickers).confirm = true // nothing discovered: burrow asks before reloading at 8k
	_, _, err := Dispatch(context.Background(), a, "/effort low")
	require(t, err == nil && b.unloads == 1 && b.configOK == 1, err, b.unloads, b.configOK, out.String())
	require(t, strings.Contains(out.String(), "effort low"), out.String())
}

// Final review I6: a failed reload is reported, not shown as success,
// and diagnostics go to the error writer.
func TestEffortReportsConfigureFailure(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/qwen3:4b")
	var errb bytes.Buffer
	a.Err = &errb
	a.DMR = dmr.New((&busyDMR{failAll: true}).server(t).URL)
	a.Pickers.(*fakePickers).confirm = true
	_, _, err := Dispatch(context.Background(), a, "/effort low")
	require(t, err != nil && strings.Contains(err.Error(), "boom"), err)
	require(t, !strings.Contains(out.String(), "✓"), out.String())
}

func TestDiagnosticsGoToErrWriter(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	var errb bytes.Buffer
	a.Err = &errb
	a.DMR = dmr.New((&busyDMR{failAll: true}).server(t).URL)
	a.Cfg.Context = 4096 // explicit, so burrow configures (and that fails)
	require(t, a.StartSession(context.Background(), "ai/qwen3:4b", false) == nil)
	require(t, strings.Contains(errb.String(), "couldn't configure") && !strings.Contains(out.String(), "couldn't configure"), errb.String(), out.String())
}

// Final review I3: Ctrl-C during a slash command cancels the command, not burrow.
func TestCtrlCCancelsCommandNotApp(t *testing.T) {
	a, out, _ := newApp(t, &fakeChat{replies: []string{"hi"}}, "ai/smollm2")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select { // a pull that never finishes on its own
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // runs first: let the handler go
	a.DMR = dmr.New(srv.URL)
	a.In = strings.NewReader("/pull ai/huge\n/exit\n")
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), a) }()
	time.Sleep(300 * time.Millisecond)
	syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	select {
	case err := <-done:
		require(t, err == nil && strings.Contains(out.String(), "cancelled"), err, out.String())
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl-C did not cancel /pull", out.String())
	}
}

// Final review I4: NO_COLOR / --plain turns off colour, not line editing.
func TestUseReadlineDependsOnTTYNotColor(t *testing.T) {
	a := &App{}
	require(t, a.useReadline(true))
	require(t, !a.useReadline(false))
	a.In = strings.NewReader("")
	require(t, !a.useReadline(true))
}
