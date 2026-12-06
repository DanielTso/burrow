package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

const key = "tvly-secret-123"

func fakeTavily(t *testing.T, seen *[]map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			io.WriteString(w, `{"detail":{"error":"Unauthorized: missing or invalid API key."}}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		*seen = append(*seen, body)
		switch r.URL.Path {
		case "/search":
			io.WriteString(w, `{"query":"go","results":[
				{"title":"Go 1.27 release notes","url":"https://go.dev/doc/go1.27","content":"Go 1.27 adds ...","score":0.9},
				{"title":"Release history","url":"https://go.dev/doc/devel/release","content":"go1.27.4 (released 2026-11-20)","score":0.8}]}`)
		case "/extract":
			io.WriteString(w, `{"results":[{"url":"https://go.dev/doc/devel/release","raw_content":"Release History\n\ngo1.27.4 (released 2026-11-20) includes fixes."}],"failed_results":[]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTavilySearch(t *testing.T) {
	var seen []map[string]any
	srv := fakeTavily(t, &seen)
	tv := &Tavily{Key: key, BaseURL: srv.URL}
	rs, err := tv.Search(context.Background(), "latest go release", 5)
	require(t, err == nil, err)
	require(t, len(rs) == 2 && rs[1].URL == "https://go.dev/doc/devel/release" && strings.Contains(rs[1].Content, "go1.27.4"), rs)
	require(t, seen[0]["query"] == "latest go release" && seen[0]["max_results"] == float64(5), seen[0])
	_, sentKey := seen[0]["api_key"]
	require(t, !sentKey, "key belongs in the header, not the body")
}

func TestTavilyRead(t *testing.T) {
	var seen []map[string]any
	srv := fakeTavily(t, &seen)
	p, err := (&Tavily{Key: key, BaseURL: srv.URL}).Read(context.Background(), "https://go.dev/doc/devel/release")
	require(t, err == nil && strings.Contains(p.Text, "go1.27.4"), err, p)
	urls, _ := seen[0]["urls"].([]any)
	require(t, len(urls) == 1 && urls[0] == "https://go.dev/doc/devel/release", seen[0])
}

func TestErrorsNeverShowTheKey(t *testing.T) {
	var seen []map[string]any
	srv := fakeTavily(t, &seen)
	_, err := (&Tavily{Key: "tvly-wrong-key", BaseURL: srv.URL}).Search(context.Background(), "x", 5)
	require(t, err != nil && strings.Contains(err.Error(), "invalid API key"), err)
	require(t, !strings.Contains(err.Error(), "tvly-wrong-key"), "key leaked:", err)
}

func TestReadRejectsNonWebURLs(t *testing.T) {
	tv := &Tavily{Key: key, BaseURL: "http://127.0.0.1:1"}
	for _, u := range []string{"file:///etc/passwd", "javascript:alert(1)", "go.dev", ""} {
		_, err := tv.Read(context.Background(), u)
		require(t, err != nil, "accepted", u)
	}
}

func TestCutKeepsWholeSentences(t *testing.T) {
	text := strings.Repeat("This is a sentence. ", 200)
	got := Cut(text, 100) // tokens
	require(t, len(got) <= 100*3+40, len(got))
	require(t, strings.HasSuffix(got, "[cut to fit]"), got[len(got)-30:])
	require(t, strings.Contains(got, "sentence. [cut"), "cut mid-sentence:", got[len(got)-40:])
	require(t, Cut("short", 100) == "short")
}

// BURROW_TAVILY_URL exists for tests: it may point at this machine or an
// https address, never plain http elsewhere (the key would travel in clear).
func TestTestURLMustBeLocalOrHTTPS(t *testing.T) {
	for u, ok := range map[string]bool{
		"": true, "http://127.0.0.1:8765": true, "http://localhost:9": true, "https://proxy.example": true,
		"http://evil.example": false, "ftp://x": false,
	} {
		require(t, SafeBaseURL(u) == ok, u)
	}
}
