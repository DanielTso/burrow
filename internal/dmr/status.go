package dmr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// getJSON GETs path and decodes the answer into v.
func (c *Client) getJSON(ctx context.Context, path string, v any) error {
	resp, err := c.do(ctx, http.MethodGet, path, nil, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("model runner: bad answer from %s: %w", path, err)
	}
	return nil
}

// Version is Model Runner's version, e.g. "v1.2.11".
func (c *Client) Version(ctx context.Context) (string, error) {
	var body struct {
		Version string `json:"version"`
	}
	if err := c.getJSON(ctx, "/version", &body); err != nil {
		return "", err
	}
	if body.Version == "" {
		return "", errors.New("model runner: no version in its answer")
	}
	return body.Version, nil
}

// Backends maps each inference backend to its status text, e.g.
// "llama.cpp" -> "Running: llama.cpp unknown".
func (c *Client) Backends(ctx context.Context) (map[string]string, error) {
	var out map[string]string
	if err := c.getJSON(ctx, "/engines/status", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Running is a model Model Runner has loaded.
type Running struct {
	Model, Backend, Mode string
	LastUsed             time.Time // zero when Model Runner didn't say
}

// Loaded lists the models Model Runner has loaded right now.
func (c *Client) Loaded(ctx context.Context) ([]Running, error) {
	var body []struct {
		Backend  string `json:"backend_name"`
		Model    string `json:"model_name"`
		Mode     string `json:"mode"`
		LastUsed string `json:"last_used"`
	}
	if err := c.getJSON(ctx, "/engines/ps", &body); err != nil {
		return nil, err
	}
	out := make([]Running, 0, len(body))
	for _, b := range body {
		used, _ := time.Parse(time.RFC3339Nano, b.LastUsed)
		out = append(out, Running{Model: b.Model, Backend: b.Backend, Mode: b.Mode, LastUsed: used})
	}
	return out, nil
}

// DiskUsage is the bytes the downloaded models take up.
func (c *Client) DiskUsage(ctx context.Context) (int64, error) {
	var body struct {
		Models *int64 `json:"models_disk_usage"`
	}
	if err := c.getJSON(ctx, "/engines/df", &body); err != nil {
		return 0, err
	}
	if body.Models == nil {
		return 0, errors.New("model runner: no models_disk_usage in its answer")
	}
	return *body.Models, nil
}
