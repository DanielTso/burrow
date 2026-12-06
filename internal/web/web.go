// Package web searches the web and reads pages for the model, through a
// search provider. Today that's Tavily, with the user's own key; Provider
// lets others (DuckDuckGo, SearXNG) be added without touching the rest.
//
// burrow contacts only the provider: Tavily fetches the pages itself.
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Result is one search hit.
type Result struct {
	Title, URL, Content string
}

// Page is one page's text.
type Page struct {
	URL, Text string
}

// Provider searches and reads.
type Provider interface {
	Name() string
	Search(ctx context.Context, query string, n int) ([]Result, error)
	Read(ctx context.Context, pageURL string) (Page, error)
}

// Tavily is the Tavily API (https://tavily.com). The key goes only in the
// Authorization header, and never into an error.
type Tavily struct {
	Key     string
	BaseURL string // "" means https://api.tavily.com
	HTTP    *http.Client
}

func (*Tavily) Name() string { return "tavily" }

func (t *Tavily) Search(ctx context.Context, query string, n int) ([]Result, error) {
	var out struct {
		Results []Result `json:"results"`
	}
	err := t.post(ctx, "/search", map[string]any{"query": query, "max_results": n, "search_depth": "basic", "include_answer": false}, &out)
	return out.Results, err
}

func (t *Tavily) Read(ctx context.Context, pageURL string) (Page, error) {
	if u, err := url.Parse(pageURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Page{}, fmt.Errorf("can only read http(s) pages, not %q", pageURL)
	}
	var out struct {
		Results []struct {
			URL        string `json:"url"`
			RawContent string `json:"raw_content"`
		} `json:"results"`
		Failed []struct {
			Error string `json:"error"`
		} `json:"failed_results"`
	}
	if err := t.post(ctx, "/extract", map[string]any{"urls": []string{pageURL}, "extract_depth": "basic"}, &out); err != nil {
		return Page{}, err
	}
	if len(out.Results) == 0 {
		why := "no text came back"
		if len(out.Failed) > 0 && out.Failed[0].Error != "" {
			why = out.Failed[0].Error
		}
		return Page{}, fmt.Errorf("couldn't read %s: %s", pageURL, why)
	}
	return Page{URL: out.Results[0].URL, Text: out.Results[0].RawContent}, nil
}

func (t *Tavily) post(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	base := t.BaseURL
	if base == "" {
		base = "https://api.tavily.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.Key)
	cl := t.HTTP
	if cl == nil {
		cl = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return t.scrub(fmt.Errorf("tavily: %w", err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return t.scrub(fmt.Errorf("tavily: %w", err))
	}
	if resp.StatusCode != http.StatusOK {
		return t.scrub(fmt.Errorf("tavily: %s", apiError(resp.StatusCode, data)))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("tavily: unexpected answer: %w", err)
	}
	return nil
}

// apiError is Tavily's message for a failed request.
func apiError(status int, data []byte) string {
	var e struct {
		Detail json.RawMessage `json:"detail"`
	}
	msg := ""
	if json.Unmarshal(data, &e) == nil && len(e.Detail) > 0 {
		var d struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(e.Detail, &d) == nil && d.Error != "" {
			msg = d.Error
		} else if json.Unmarshal(e.Detail, &msg) != nil {
			msg = ""
		}
	}
	switch {
	case msg != "":
	case status == http.StatusUnauthorized:
		msg = "the key was refused"
	case status == http.StatusTooManyRequests:
		msg = "too many requests; wait a moment"
	default:
		msg = http.StatusText(status)
	}
	return fmt.Sprintf("%s (HTTP %d)", msg, status)
}

// scrub removes the key from an error, wherever an HTTP library put it.
func (t *Tavily) scrub(err error) error {
	if t.Key == "" || !strings.Contains(err.Error(), t.Key) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), t.Key, "[key]"))
}

// SafeBaseURL says whether a BaseURL override may carry the key: empty (the
// real API), https, or plain http to this machine (a test server).
func SafeBaseURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return u.Host != ""
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

// Cut shortens text to about tokens tokens (3 characters each, burrow's
// estimate), ending at a sentence or line break, and says it was cut.
func Cut(text string, tokens int) string {
	limit := tokens * 3
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) { // don't split a character
		limit--
	}
	t := text[:limit]
	if i := max(strings.LastIndex(t, ". "), strings.LastIndex(t, "\n")); i > limit/2 {
		t = t[:i+1]
	}
	return strings.TrimRight(t, " ") + " [cut to fit]"
}
