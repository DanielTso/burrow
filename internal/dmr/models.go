package dmr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Model is one locally available model, as DMR reports it.
type Model struct {
	ID     string
	Params string // e.g. "7.25 B", "361.82 M"
	Quant  string
	Size   string // e.g. "4.07 GiB"
	Arch   string
}

func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	resp, err := c.do(ctx, http.MethodGet, "/engines/v1/models", nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body struct {
		Data []struct {
			ID  string `json:"id"`
			DMR struct {
				Architecture string `json:"architecture"`
				Parameters   string `json:"parameters"`
				Quantization string `json:"quantization"`
				Size         string `json:"size"`
			} `json:"dmr"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("model runner: bad model list: %w", err)
	}
	out := make([]Model, 0, len(body.Data))
	for _, d := range body.Data {
		out = append(out, Model{ID: d.ID, Params: d.DMR.Parameters, Quant: d.DMR.Quantization, Size: d.DMR.Size, Arch: d.DMR.Architecture})
	}
	return out, nil
}

func (c *Client) Delete(ctx context.Context, ref string) error {
	resp, err := c.do(ctx, http.MethodDelete, "/models/"+strings.ReplaceAll(ref, " ", "%20"), nil, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// PullEvent is one progress message from a pull.
type PullEvent struct {
	Type, Message string
	Total         int64
	LayerID       string
	LayerSize     int64
	LayerCurrent  int64
}

type pullWire struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Total   int64  `json:"total"`
	Layer   *struct {
		ID      string `json:"id"`
		Size    int64  `json:"size"`
		Current int64  `json:"current"`
	} `json:"layer"`
}

// PullProgress adds up a pull's layers into one figure.
type PullProgress struct{ layers map[string][2]int64 }

// Add records e and returns the bytes done and the total so far.
func (p *PullProgress) Add(e PullEvent) (current, total int64) {
	if p.layers == nil {
		p.layers = map[string][2]int64{}
	}
	if e.LayerID != "" {
		p.layers[e.LayerID] = [2]int64{e.LayerCurrent, e.LayerSize}
	}
	for _, l := range p.layers {
		current += l[0]
		total += l[1]
	}
	return current, max(total, e.Total)
}

// Pull downloads or updates ref, reporting progress. It succeeds only if
// DMR sends a "success" event; an "error" event becomes the returned error.
func (c *Client) Pull(ctx context.Context, ref string, onEvent func(PullEvent)) error {
	resp, err := c.do(ctx, http.MethodPost, "/models/create", map[string]string{"from": ref}, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	stop := context.AfterFunc(ctx, func() { resp.Body.Close() })
	defer stop()

	dec := json.NewDecoder(resp.Body) // objects may or may not be newline-separated
	for {
		var w pullWire
		if err := dec.Decode(&w); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("pull of %s ended before it finished", ref)
			}
			return fmt.Errorf("pull of %s: bad progress data: %w", ref, err)
		}
		e := PullEvent{Type: w.Type, Message: w.Message, Total: w.Total}
		if w.Layer != nil {
			e.LayerID, e.LayerSize, e.LayerCurrent = w.Layer.ID, w.Layer.Size, w.Layer.Current
		}
		onEvent(e)
		switch w.Type {
		case "error":
			return fmt.Errorf("pull of %s failed: %s", ref, w.Message)
		case "success":
			return nil
		}
	}
}

type LlamacppOpts struct {
	ReasoningBudget *int `json:"reasoning-budget,omitempty"`
}

type ConfigureRequest struct {
	Model       string        `json:"model"`
	ContextSize int           `json:"context-size,omitempty"`
	Llamacpp    *LlamacppOpts `json:"llamacpp,omitempty"`
}

// Configure sets per-model runtime options. DMR reloads the model to apply them.
func (c *Client) Configure(ctx context.Context, r ConfigureRequest) error {
	resp, err := c.do(ctx, http.MethodPost, "/engines/_configure", r, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// ContextSize is the context window Model Runner has stored for model, or
// 0 when it has none (an empty answer, no context-size, or no such endpoint).
func (c *Client) ContextSize(ctx context.Context, model string) (int, error) {
	resp, err := c.do(ctx, http.MethodGet, "/engines/_configure?model="+url.QueryEscape(model), nil, "")
	if err != nil {
		if strings.Contains(err.Error(), "(HTTP 404)") {
			return 0, nil
		}
		return 0, err
	}
	defer resp.Body.Close()
	var list []struct {
		Config map[string]any `json:"Config"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil || len(list) == 0 {
		return 0, nil
	}
	n, _ := list[0].Config["context-size"].(float64)
	return int(n), nil
}

// Unload stops a loaded model so a new configuration can apply on next use.
func (c *Client) Unload(ctx context.Context, model string) error {
	resp, err := c.do(ctx, http.MethodPost, "/engines/unload", map[string][]string{"models": {model}}, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
