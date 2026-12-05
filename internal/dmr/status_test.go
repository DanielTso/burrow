package dmr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Captured from Model Runner v1.2.11 on 2026-12-05.
const (
	realVersion  = `{"version":"v1.2.11"}`
	realStatus   = `{"llama.cpp":"Running: llama.cpp unknown","mlx":"Not Installed: only supported on Apple Silicon","vllm":"Not Installed: binary not found"}`
	realPsIdle   = `[]`
	realPsLoaded = `[{"backend_name":"llama.cpp","model_name":"ai/smollm2","mode":"completion","last_used":"2026-12-05T15:54:41.959471108Z"}]`
	realDF       = `{"models_disk_usage":26628525984,"default_backend_disk_usage":101767481}`
)

// answers serves body for path with GET and 404s everything else.
func answers(t *testing.T, path, body string) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL)
}

func TestVersion(t *testing.T) {
	v, err := answers(t, "/version", realVersion).Version(context.Background())
	require(t, err == nil && v == "v1.2.11", v, err)
	_, err = answers(t, "/version", `{}`).Version(context.Background())
	require(t, err != nil, "an answer with no version is an error")
	_, err = answers(t, "/other", realVersion).Version(context.Background())
	require(t, err != nil && strings.Contains(err.Error(), "404"), err)
}

func TestBackends(t *testing.T) {
	m, err := answers(t, "/engines/status", realStatus).Backends(context.Background())
	require(t, err == nil && len(m) == 3, m, err)
	require(t, m["llama.cpp"] == "Running: llama.cpp unknown" && m["vllm"] == "Not Installed: binary not found", m)
	_, err = answers(t, "/engines/status", `[1,2]`).Backends(context.Background())
	require(t, err != nil, "a list is not a status map")
}

func TestLoaded(t *testing.T) {
	r, err := answers(t, "/engines/ps", realPsIdle).Loaded(context.Background())
	require(t, err == nil && len(r) == 0, r, err)
	r, err = answers(t, "/engines/ps", realPsLoaded).Loaded(context.Background())
	require(t, err == nil && len(r) == 1, r, err)
	want := time.Date(2026, 12, 5, 15, 54, 41, 959471108, time.UTC)
	require(t, r[0].Model == "ai/smollm2" && r[0].Backend == "llama.cpp" && r[0].Mode == "completion" &&
		r[0].LastUsed.Equal(want), r[0])
}

func TestLoadedToleratesBadTimestamp(t *testing.T) {
	r, err := answers(t, "/engines/ps", `[{"model_name":"ai/x","last_used":"yesterday"}]`).Loaded(context.Background())
	require(t, err == nil && len(r) == 1 && r[0].Model == "ai/x" && r[0].LastUsed.IsZero(), r, err)
}

func TestDiskUsage(t *testing.T) {
	n, err := answers(t, "/engines/df", realDF).DiskUsage(context.Background())
	require(t, err == nil && n == 26628525984, n, err)
	_, err = answers(t, "/engines/df", `{"default_backend_disk_usage":1}`).DiskUsage(context.Background())
	require(t, err != nil, "no models_disk_usage must not read as 0 bytes")
	n, err = answers(t, "/engines/df", `{"models_disk_usage":0}`).DiskUsage(context.Background())
	require(t, err == nil && n == 0, n, err) // an empty store is a real answer
}

func TestStatusCallsReportNoRunner(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := New(url).Version(context.Background())
	require(t, errors.Is(err, ErrNoRunner), err)
}
