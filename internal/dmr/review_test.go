package dmr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Final review I2: a dropped stream must point at the fix.
func TestStreamDropMentionsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"Hi"}}]}`)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer srv.Close()
	_, err := New(srv.URL).Stream(context.Background(), ChatRequest{Model: "m"}, func(Delta) {})
	require(t, errors.Is(err, ErrStreamInterrupted) && strings.Contains(err.Error(), "docker model status"), err)
}

// Final review (declined item, confirmed on this machine): DMR answers
// 409 "runner already active" when configuring a loaded model.
func TestConfigureRunnerActive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, "runner already active\n")
	}))
	defer srv.Close()
	err := New(srv.URL).Configure(context.Background(), ConfigureRequest{Model: "ai/qwen3", ContextSize: 8192})
	require(t, errors.Is(err, ErrRunnerActive), err)
}

func TestUnloadBody(t *testing.T) {
	var path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, body = r.URL.Path, string(b)
		io.WriteString(w, `{"unloaded_runners":1}`)
	}))
	defer srv.Close()
	err := New(srv.URL).Unload(context.Background(), "ai/qwen3:4b")
	require(t, err == nil && path == "/engines/unload" && body == `{"models":["ai/qwen3:4b"]}`, err, path, body)
}
