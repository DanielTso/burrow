package dmr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func streamFrom(t *testing.T, h http.HandlerFunc) (Usage, error) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL).Stream(context.Background(), ChatRequest{Model: "m"}, func(Delta) {})
}

func TestStreamMidStreamErrorShowsMessage(t *testing.T) {
	_, err := streamFrom(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"a"}}]}`, `{"error":{"message":"Context size has been exceeded."}}`)
	})
	require(t, errors.Is(err, ErrContextExceeded), err)
	require(t, strings.Contains(err.Error(), "Context size has been exceeded") && !strings.Contains(err.Error(), "stopped mid-reply"), err)
}

func TestStreamOtherErrorObject(t *testing.T) {
	_, err := streamFrom(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"error":{"message":"boom"}}`)
	})
	require(t, err != nil && strings.Contains(err.Error(), "Model Runner: boom") && !errors.Is(err, ErrStreamInterrupted), err)
}

func TestStreamParsesTimingsAndFinish(t *testing.T) {
	u, err := streamFrom(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"content":"a"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":150,"completion_tokens":9},"timings":{"cache_n":120,"prompt_n":30,"predicted_per_second":8.3}}`,
			`[DONE]`)
	})
	require(t, err == nil && u.FinishReason == "length" && u.CachedTokens == 120 && u.GenPerSec == 8.3 && u.PromptTokens == 150, u, err)
}

func TestHTTP400ContextExceeded(t *testing.T) {
	_, err := streamFrom(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":{"message":"the request exceeds the available context size"}}`))
	})
	require(t, errors.Is(err, ErrContextExceeded), err)
}

func TestContextSizeDiscovery(t *testing.T) {
	for body, want := range map[string]int{
		`[{"Model":"ai/qwen3","Config":{"context-size":32768}}]`: 32768,
		`[]`:              0,
		`[{"Config":{}}]`: 0,
		"404":             0,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/engines/_configure" || r.URL.Query().Get("model") != "ai/qwen3" {
				t.Errorf("unexpected %s %s", r.Method, r.URL)
			}
			if body == "404" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(body))
		}))
		n, err := New(srv.URL).ContextSize(context.Background(), "ai/qwen3")
		srv.Close()
		require(t, err == nil && n == want, body, n, err)
	}
}
