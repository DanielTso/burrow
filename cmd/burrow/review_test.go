package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Final review C1: an open pipe that never sends anything must not trap
// the user: Ctrl-C stops burrow with 130.
func TestOneShotOpenPipeCtrlC(t *testing.T) {
	interrupt := selfInterrupt(t)
	srv := fakeDMR(t, nil)
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan int, 1)
	var out, errb bytes.Buffer
	go func() {
		done <- run([]string{"-p", "hi", "-m", "ai/smollm2", "--url", srv.URL}, pr, &out, &errb, env(t))
	}()
	time.Sleep(300 * time.Millisecond)
	interrupt()
	select {
	case code := <-done:
		require(t, code == 130, code, errb.String())
	case <-time.After(3 * time.Second):
		t.Fatal("burrow -p ignored Ctrl-C while waiting on stdin")
	}
}

// It says what it is waiting for, and still uses input that arrives late
// (curl | burrow -p "summarize" must keep working).
func TestOneShotWaitingHintThenLateInput(t *testing.T) {
	old := stdinHintAfter
	stdinHintAfter = 50 * time.Millisecond
	defer func() { stdinHintAfter = old }()
	srv := fakeDMR(t, nil)
	pr, pw := io.Pipe()
	var out bytes.Buffer
	errb := &hintWriter{seen: make(chan struct{})}
	go func() { // the input arrives only after burrow has said it's waiting, however slow startup is
		select {
		case <-errb.seen:
		case <-time.After(5 * time.Second):
		}
		io.WriteString(pw, "LATE")
		pw.Close()
	}()
	code := run([]string{"-p", "hi", "-m", "ai/smollm2", "--url", srv.URL}, pr, &out, errb, env(t))
	require(t, code == 0 && strings.Contains(errb.String(), "waiting for input on stdin"), code, errb.String())
}

// hintWriter is stderr that closes seen once burrow says it's waiting on stdin.
type hintWriter struct {
	bytes.Buffer
	seen chan struct{}
	once sync.Once
}

func (w *hintWriter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if strings.Contains(w.Buffer.String(), "waiting for input") {
		w.once.Do(func() { close(w.seen) })
	}
	return n, err
}

type endless struct{ n int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	e.n += len(p)
	if e.n > 64<<20 {
		return 0, io.EOF
	}
	return len(p), nil
}

// A huge pipe is not slurped into memory before the size check.
func TestOneShotStdinCapped(t *testing.T) {
	srv := fakeDMR(t, nil)
	src := &endless{}
	var out, errb bytes.Buffer
	code := run([]string{"-p", "x", "-m", "ai/smollm2", "--url", srv.URL}, src, &out, &errb, env(t))
	require(t, code == 2 && src.n < 1<<20, code, src.n, errb.String())
}

// Final review I1: the first-run hint names a model that exists (lowercase tag).
func TestNoModelsHintLowercase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	var out, errb bytes.Buffer
	code := run([]string{"-p", "x", "--url", srv.URL}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 1 && strings.Contains(errb.String(), "ai/qwen3:4b") && !strings.Contains(errb.String(), "4B"), code, errb.String())
}

// Final review I6: diagnostics never end up in the answer on stdout.
func TestOneShotDiagnosticsOnStderr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/engines/v1/models":
			io.WriteString(w, `{"data":[{"id":"ai/smollm2","dmr":{"parameters":"361.82 M"}}]}`)
		case "/engines/_configure":
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer srv.Close()
	home := t.TempDir() // an explicit context makes burrow configure, which fails here
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("context = 4096\n"), 0o644)
	e := func(k string) string {
		if k == "BURROW_HOME" {
			return home
		}
		return ""
	}
	var out, errb bytes.Buffer
	code := run([]string{"-p", "hi", "-m", "ai/smollm2", "--url", srv.URL}, strings.NewReader(""), &out, &errb, e)
	require(t, code == 0 && out.String() == "Hello\n" && strings.Contains(errb.String(), "couldn't configure"), code, out.String(), errb.String())
}

func TestOneShotCountsSystemAndMemory(t *testing.T) {
	srv := fakeDMR(t, nil)
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "memory"), 0o755)
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[models.\"ai/smollm2\"]\ncontext = 1024\n[memory]\nmax_tokens = 5000\n"), 0o644)
	os.WriteFile(filepath.Join(home, "memory", "USER.md"), []byte(strings.Repeat("- likes Go a lot\n", 125)), 0o644) // ~2,000 chars
	e := func(k string) string {
		if k == "BURROW_HOME" {
			return home
		}
		return ""
	}
	var out, errb bytes.Buffer
	code := run([]string{"-p", strings.Repeat("q", 900), "-m", "ai/smollm2", "--url", srv.URL}, strings.NewReader(""), &out, &errb, e)
	require(t, code == 2 && strings.Contains(errb.String(), "context is 1024"), code, errb.String())
}

// Final review: a cut-off one-shot answer says so on stderr.
func TestOneShotCutOffNotice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/engines/v1/models":
			io.WriteString(w, `{"data":[{"id":"ai/smollm2","dmr":{"parameters":"361.82 M"}}]}`)
		case "/engines/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var out, errb bytes.Buffer
	code := run([]string{"-p", "hi", "-m", "smollm2", "--url", srv.URL}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 0 && out.String() == "Hel\n" && strings.Contains(errb.String(), "length limit"), code, out.String(), errb.String())
}
