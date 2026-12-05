package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	"burrow/internal/dmr"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

// selfInterrupt returns a func that sends this process Ctrl-C. Windows can't
// send that to its own process, so the test is skipped there.
func selfInterrupt(t *testing.T) func() {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't send Ctrl-C to its own process")
	}
	p, err := os.FindProcess(os.Getpid())
	require(t, err == nil, err)
	return func() { require(t, p.Signal(os.Interrupt) == nil, "couldn't send Ctrl-C") }
}

func fakeDMR(t *testing.T, lastReq *dmr.ChatRequest) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/engines/v1/models":
			io.WriteString(w, `{"data":[{"id":"ai/smollm2","dmr":{"parameters":"361.82 M","size":"256 MiB"}}]}`)
		case "/engines/_configure":
			w.WriteHeader(http.StatusAccepted)
		case "/engines/v1/chat/completions":
			if lastReq != nil {
				json.NewDecoder(r.Body).Decode(lastReq)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func env(t *testing.T) func(string) string {
	home := t.TempDir()
	return func(k string) string {
		switch k {
		case "BURROW_HOME":
			return home
		}
		return ""
	}
}

func TestOneShotPrintsAnswer(t *testing.T) {
	srv := fakeDMR(t, nil)
	var out, errb bytes.Buffer
	code := run([]string{"-p", "hi", "-m", "ai/smollm2", "--url", srv.URL}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 0 && out.String() == "Hello\n", code, out.String(), errb.String())
}

func TestOneShotPipedStdin(t *testing.T) {
	var req dmr.ChatRequest
	srv := fakeDMR(t, &req)
	var out, errb bytes.Buffer
	code := run([]string{"-p", "summarize", "-m", "smollm2", "--url", srv.URL}, strings.NewReader("THE FILE"), &out, &errb, env(t))
	require(t, code == 0, code, errb.String())
	last := req.Messages[len(req.Messages)-1].Content
	require(t, last == "summarize\n\nTHE FILE", last)
}

func TestOneShotInputTooLarge(t *testing.T) {
	srv := fakeDMR(t, nil)
	var out, errb bytes.Buffer
	code := run([]string{"-p", "x", "-m", "ai/smollm2", "--url", srv.URL}, strings.NewReader(strings.Repeat("a", 40000)), &out, &errb, env(t))
	require(t, code == 2 && strings.Contains(errb.String(), "context is 8192"), code, errb.String())
}

func TestNoRunnerExit1(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	var out, errb bytes.Buffer
	code := run([]string{"-p", "hi", "-m", "ai/smollm2", "--url", "http://" + addr}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 1 && strings.Contains(errb.String(), "docker model status"), code, errb.String())
}

func TestNoModelNoTTYErrors(t *testing.T) {
	srv := fakeDMR(t, nil)
	var out, errb bytes.Buffer
	code := run([]string{"-p", "hi", "--url", srv.URL}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 1 && strings.Contains(errb.String(), "-m"), code, errb.String())
}

func TestBadEffortFlag(t *testing.T) {
	srv := fakeDMR(t, nil)
	var out, errb bytes.Buffer
	code := run([]string{"-p", "hi", "-m", "ai/smollm2", "-e", "max", "--url", srv.URL}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 2 && strings.Contains(errb.String(), "effort"), code, errb.String())
}

func TestVersionFlag(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--version"}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 0 && strings.HasPrefix(out.String(), "burrow "), code, out.String())
}

func TestDoctorFlagPrintsReportAndExits(t *testing.T) {
	srv := fakeDMR(t, nil) // answers the model list only: the other rows say unknown
	var out, errb bytes.Buffer
	code := run([]string{"--doctor", "--url", srv.URL}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 0, code, errb.String())
	s := out.String()
	require(t, strings.Contains(s, "Model Runner   version unknown at "+srv.URL) && strings.Contains(s, "Loaded         unknown") &&
		strings.Contains(s, "Memory         ") && strings.Contains(s, "ai/smollm2"), s)
}

func TestDoctorFlagExits1WhenModelRunnerIsDown(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	var out, errb bytes.Buffer
	code := run([]string{"--doctor", "--url", "http://" + addr}, strings.NewReader(""), &out, &errb, env(t))
	require(t, code == 1 && strings.Contains(out.String(), "not reachable at http://"+addr) &&
		strings.Contains(errb.String(), "not reachable"), code, out.String(), errb.String())
}
