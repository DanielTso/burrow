package dmr

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Captured from this machine's DMR on 2026-11-28.
const realModels = `{"object":"list","data":[{"id":"ai/mistral:latest","object":"model","created":1742892702,"owned_by":"docker","dmr":{"architecture":"llama","parameters":"7.25 B","quantization":"IQ2_XXS/Q4_K_M","size":"4.07 GiB"}},{"id":"ai/smollm2","object":"model","created":1742816981,"owned_by":"docker","dmr":{"architecture":"llama","parameters":"361.82 M","quantization":"IQ2_XXS/Q4_K_M","size":"256.35 MiB"}}]}`

func TestListModelsParsesDMRFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require(t, r.URL.Path == "/engines/v1/models", r.URL.Path)
		io.WriteString(w, realModels)
	}))
	defer srv.Close()
	ms, err := New(srv.URL).ListModels(context.Background())
	require(t, err == nil && len(ms) == 2, ms, err)
	require(t, ms[0].ID == "ai/mistral:latest" && ms[0].Params == "7.25 B" && ms[0].Size == "4.07 GiB" &&
		ms[0].Quant == "IQ2_XXS/Q4_K_M" && ms[0].Arch == "llama", ms[0])
}

func pullServer(t *testing.T, status int, body string, gotBody *string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require(t, r.Method == http.MethodPost && r.URL.Path == "/models/create", r.Method, r.URL.Path)
		require(t, r.Header.Get("Accept") == "application/json", r.Header.Get("Accept"))
		b, _ := io.ReadAll(r.Body)
		if gotBody != nil {
			*gotBody = string(b)
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
}

func TestPullProgressAndSuccess(t *testing.T) {
	var sent string
	srv := pullServer(t, 200,
		`{"type":"progress","message":"Downloaded 1 MB","total":100,"layer":{"id":"sha256:a","size":100,"current":10},"mode":"pull"}`+
			`{"type":"progress","message":"Downloaded 2 MB","total":100,"layer":{"id":"sha256:a","size":100,"current":100}}`+"\n"+
			`{"type":"success","message":"Model pulled successfully"}`, &sent)
	defer srv.Close()
	var evs []PullEvent
	err := New(srv.URL).Pull(context.Background(), "ai/smollm2", func(e PullEvent) { evs = append(evs, e) })
	require(t, err == nil, err)
	require(t, sent == `{"from":"ai/smollm2"}`, sent)
	require(t, len(evs) == 3 && evs[0].LayerCurrent == 10 && evs[1].LayerCurrent == 100 && evs[0].Total == 100 &&
		evs[0].LayerID == "sha256:a" && evs[2].Type == "success", evs)
}

func TestPullErrorEvent(t *testing.T) {
	srv := pullServer(t, 200, `{"type":"error","message":"manifest unknown"}`, nil)
	defer srv.Close()
	err := New(srv.URL).Pull(context.Background(), "ai/nope", func(PullEvent) {})
	require(t, err != nil && strings.Contains(err.Error(), "manifest unknown"), err)
}

func TestPullHTTP404(t *testing.T) {
	srv := pullServer(t, 404, "not found", nil)
	defer srv.Close()
	err := New(srv.URL).Pull(context.Background(), "ai/nope", func(PullEvent) {})
	require(t, err != nil && strings.Contains(err.Error(), "not found"), err)
}

func TestPullStreamCutBeforeSuccess(t *testing.T) {
	srv := pullServer(t, 200, `{"type":"progress","message":"x","total":100}`, nil)
	defer srv.Close()
	err := New(srv.URL).Pull(context.Background(), "ai/x", func(PullEvent) {})
	require(t, err != nil, "pull without success event must fail")
}

func TestConfigureBody(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require(t, r.Method == http.MethodPost && r.URL.Path == "/engines/_configure", r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	b := 512
	err := New(srv.URL).Configure(context.Background(), ConfigureRequest{Model: "ai/qwen3", ContextSize: 8192, Llamacpp: &LlamacppOpts{ReasoningBudget: &b}})
	require(t, err == nil, err)
	require(t, sent == `{"model":"ai/qwen3","context-size":8192,"llamacpp":{"reasoning-budget":512}}`, sent)
}

func TestDeleteSendsPath(t *testing.T) {
	var path, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, method = r.URL.Path, r.Method
	}))
	defer srv.Close()
	err := New(srv.URL).Delete(context.Background(), "ai/smollm2")
	require(t, err == nil && method == http.MethodDelete && path == "/models/ai/smollm2", method, path, err)
}
