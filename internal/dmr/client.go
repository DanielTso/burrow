// Package dmr is a small client for Docker Model Runner's HTTP API.
// It uses only the standard library.
package dmr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultCandidates are probed, in order, when no URL is configured.
var DefaultCandidates = []string{
	"http://localhost:12434",
	"http://model-runner.docker.internal:12434",
	"http://172.17.0.1:12434",
}

var (
	ErrNoRunner          = errors.New("Model Runner not reachable")
	ErrStreamInterrupted = errors.New("reply stream ended early")
	// ErrRunnerActive: DMR won't reconfigure a model while it is loaded (HTTP 409).
	ErrRunnerActive = errors.New("model is loaded")
	// ErrContextExceeded: the request didn't fit the model's context window.
	ErrContextExceeded = errors.New("context is full")
)

// Client talks to one DMR base URL.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New returns a client with no overall timeout; requests are bounded by their ctx.
func New(baseURL string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{}}
}

// Resolve returns explicit if set, else the first candidate whose
// /engines/v1/models answers within 1s.
func Resolve(ctx context.Context, explicit string, candidates []string) (string, error) {
	if explicit != "" {
		return strings.TrimRight(explicit, "/"), nil
	}
	probe := &http.Client{Timeout: time.Second}
	for _, c := range candidates {
		c = strings.TrimRight(c, "/")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c+"/engines/v1/models", nil)
		if err != nil {
			continue
		}
		resp, err := probe.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return c, nil
		}
	}
	return "", fmt.Errorf("%w at %s — is it running? try: docker model status",
		ErrNoRunner, strings.Join(candidates, ", "))
}

// do sends a request and turns non-2xx responses into errors carrying DMR's message.
func (c *Client) do(ctx context.Context, method, path string, body any, accept string) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w (%v) — try: docker model status", ErrNoRunner, err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, httpError(resp)
	}
	return resp, nil
}

func httpError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	msg := strings.TrimSpace(string(b))
	var j struct {
		Error any    `json:"error"`
		Msg   string `json:"message"`
	}
	if json.Unmarshal(b, &j) == nil {
		switch e := j.Error.(type) {
		case string:
			msg = e
		case map[string]any:
			if m, ok := e["message"].(string); ok {
				msg = m
			}
		}
		if msg == "" && j.Msg != "" {
			msg = j.Msg
		}
	}
	if msg == "" {
		msg = resp.Status
	}
	if resp.StatusCode == http.StatusConflict {
		return fmt.Errorf("%w: model runner: %s (HTTP %d)", ErrRunnerActive, msg, resp.StatusCode)
	}
	return runnerError(msg, fmt.Sprintf(" (HTTP %d)", resp.StatusCode))
}
