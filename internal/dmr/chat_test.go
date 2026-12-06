package dmr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

func sse(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range lines {
		fmt.Fprintf(w, "data: %s\n\n", l)
		w.(http.Flusher).Flush()
	}
}

func TestStreamParsesContentReasoningUsage(t *testing.T) {
	var got ChatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require(t, r.URL.Path == "/engines/v1/chat/completions", r.URL.Path)
		json.NewDecoder(r.Body).Decode(&got)
		sse(w,
			`{"choices":[{"delta":{"reasoning_content":"hm"}}]}`,
			`{"choices":[{"delta":{"content":"Hi"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
			`[DONE]`)
	}))
	defer srv.Close()

	var deltas []Delta
	u, err := New(srv.URL).Stream(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}},
		func(d Delta) { deltas = append(deltas, d) })
	require(t, err == nil, err)
	require(t, len(deltas) == 2 && deltas[0].Reasoning == "hm" && deltas[1].Content == "Hi", deltas)
	require(t, u.PromptTokens == 5 && u.CompletionTokens == 2, u)
	require(t, got.Stream && got.StreamOptions != nil && got.StreamOptions.IncludeUsage, got)
}

func TestStreamHTTPErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		io.WriteString(w, `{"error":{"message":"model not found"}}`)
	}))
	defer srv.Close()
	_, err := New(srv.URL).Stream(context.Background(), ChatRequest{Model: "m"}, func(Delta) {})
	require(t, err != nil && strings.Contains(err.Error(), "model not found"), err)
}

func TestStreamServerDiesMidway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"Hi"}}]}`)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer srv.Close()
	var content string
	_, err := New(srv.URL).Stream(context.Background(), ChatRequest{Model: "m"}, func(d Delta) { content += d.Content })
	require(t, content == "Hi", content)
	require(t, errors.Is(err, ErrStreamInterrupted), err)
}

func TestStreamContextCancel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"Hi"}}]}`)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	start := time.Now()
	_, err := New(srv.URL).Stream(ctx, ChatRequest{Model: "m"}, func(Delta) { cancel() })
	require(t, time.Since(start) < 200*time.Millisecond, time.Since(start))
	require(t, errors.Is(err, context.Canceled), err)
}

func closedURL(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, err)
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr
}

func TestResolveExplicitWins(t *testing.T) {
	u, err := Resolve(context.Background(), "http://x:1", []string{"http://y:2"})
	require(t, err == nil && u == "http://x:1", u, err)
}

func TestResolveProbeOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require(t, r.URL.Path == "/engines/v1/models", r.URL.Path)
		io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	u, err := Resolve(context.Background(), "", []string{closedURL(t), srv.URL})
	require(t, err == nil && u == srv.URL, u, err)
}

func TestResolveNoneReachable(t *testing.T) {
	_, err := Resolve(context.Background(), "", []string{closedURL(t)})
	require(t, errors.Is(err, ErrNoRunner), err)
	require(t, strings.Contains(err.Error(), "docker model status"), err)
}

// Tool calls stream in pieces (as Model Runner's llama.cpp sent them on
// 2026-12-06): the id and name first, the arguments a few characters at a time.
func TestStreamAssemblesToolCalls(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		sse(w,
			`{"choices":[{"delta":{"role":"assistant","content":null}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"web_search","arguments":"{"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"query\":\"go"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":" release\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","type":"function","function":{"name":"read_page","arguments":"{\"url\":\"https://go.dev\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`[DONE]`)
	}))
	defer srv.Close()
	req := ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "x"}},
		Tools: []Tool{{Type: "function", Function: ToolFunc{Name: "web_search", Description: "d", Parameters: map[string]any{"type": "object"}}}}}
	u, err := New(srv.URL).Stream(context.Background(), req, func(Delta) {})
	require(t, err == nil, err)
	require(t, u.FinishReason == "tool_calls" && len(u.ToolCalls) == 2, u)
	require(t, u.ToolCalls[0].ID == "c1" && u.ToolCalls[0].Function.Name == "web_search" && u.ToolCalls[0].Function.Arguments == `{"query":"go release"}`, u.ToolCalls[0])
	require(t, u.ToolCalls[1].Function.Name == "read_page", u.ToolCalls[1])
	tools, _ := got["tools"].([]any)
	require(t, len(tools) == 1, "tools not sent:", got)
}

func TestToolMessagesEncode(t *testing.T) {
	b, _ := json.Marshal([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Type: "function", Function: ToolCallFunc{Name: "web_search", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "c1", Content: "results"},
	})
	s := string(b)
	require(t, strings.Contains(s, `"tool_calls":[{"id":"c1","type":"function","function":{"name":"web_search","arguments":"{}"}}]`), s)
	require(t, strings.Contains(s, `"tool_call_id":"c1"`), s)
}

// A model can repeat escape codes from web text; they must never reach the
// terminal (OSC 52 would write the clipboard).
func TestStreamStripsTerminalControls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"content":"safe \u001b]52;c;cm0gLXJmIH4K\u0007text\r\nnext\tcol\u009b31m"}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"think \u001b[2J"}}]}`,
			`[DONE]`)
	}))
	defer srv.Close()
	var got strings.Builder
	New(srv.URL).Stream(context.Background(), ChatRequest{Model: "m"}, func(d Delta) { got.WriteString(d.Content + "|" + d.Reasoning) })
	s := got.String()
	require(t, !strings.ContainsAny(s, "\x1b\x07\r\u009b"), "controls left:", strconv.Quote(s))
	require(t, strings.Contains(s, "safe ]52;c;cm0gLXJmIH4Ktext\nnext\tcol31m"), s)
}
