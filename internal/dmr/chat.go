package dmr

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type Message struct {
	Role             string `json:"role"`
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type ChatRequest struct {
	Model              string         `json:"model"`
	Messages           []Message      `json:"messages"`
	Stream             bool           `json:"stream"`
	MaxTokens          int            `json:"max_tokens,omitempty"`
	Temperature        *float64       `json:"temperature,omitempty"`
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
	StreamOptions      *StreamOptions `json:"stream_options,omitempty"`
}

// Delta is one streamed piece of the reply.
type Delta struct {
	Content, Reasoning string
}

// Usage is what the server reported about a reply. The last three fields
// come from llama.cpp's timings and finish_reason, not the usage object.
type Usage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	CachedTokens     int     `json:"-"` // prompt tokens reused from the cache
	GenPerSec        float64 `json:"-"`
	FinishReason     string  `json:"-"` // "stop", "length", ...
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage   *Usage `json:"usage"`
	Timings *struct {
		CacheN             int     `json:"cache_n"`
		PredictedPerSecond float64 `json:"predicted_per_second"`
	} `json:"timings"`
	Error json.RawMessage `json:"error"`
}

// runnerError turns a message from Model Runner into an error, marking the
// "context is full" kind so callers can trim and retry.
func runnerError(msg, suffix string) error {
	l := strings.ToLower(msg)
	if strings.Contains(l, "context") && strings.Contains(l, "exceed") {
		return fmt.Errorf("%w: Model Runner: %s%s", ErrContextExceeded, msg, suffix)
	}
	return fmt.Errorf("Model Runner: %s%s", msg, suffix)
}

// errorText reads an "error" value that is either a string or {"message":...}.
func errorText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Message != "" {
		return obj.Message
	}
	return strings.TrimSpace(string(raw))
}

// Stream sends a chat request and calls onDelta for each piece as it arrives.
// If the connection ends before [DONE], it returns ErrStreamInterrupted;
// if ctx is cancelled, it returns ctx's error. Pieces already delivered stay delivered.
func (c *Client) Stream(ctx context.Context, req ChatRequest, onDelta func(Delta)) (Usage, error) {
	req.Stream = true
	req.StreamOptions = &StreamOptions{IncludeUsage: true}
	resp, err := c.do(ctx, http.MethodPost, "/engines/v1/chat/completions", req, "text/event-stream")
	if err != nil {
		return Usage{}, err
	}
	defer resp.Body.Close()

	// Close the body promptly on cancel so a blocked Scan returns.
	stop := context.AfterFunc(ctx, func() { resp.Body.Close() })
	defer stop()

	var usage Usage
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue // blank lines, ":" comments, event: lines
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			return usage, nil
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return usage, fmt.Errorf("model runner sent bad stream data: %w", err)
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			return usage, runnerError(errorText(ch.Error), "")
		}
		if ch.Usage != nil {
			usage.PromptTokens, usage.CompletionTokens = ch.Usage.PromptTokens, ch.Usage.CompletionTokens
		}
		if ch.Timings != nil {
			usage.CachedTokens, usage.GenPerSec = ch.Timings.CacheN, ch.Timings.PredictedPerSecond
		}
		for _, choice := range ch.Choices {
			if choice.FinishReason != "" {
				usage.FinishReason = choice.FinishReason
			}
			d := Delta{Content: choice.Delta.Content, Reasoning: choice.Delta.ReasoningContent}
			if d.Content != "" || d.Reasoning != "" {
				onDelta(d)
			}
		}
	}
	if ctx.Err() != nil {
		return usage, ctx.Err()
	}
	if err := sc.Err(); err != nil {
		return usage, fmt.Errorf("%w (%v) — Model Runner stopped mid-reply; try: docker model status", ErrStreamInterrupted, err)
	}
	return usage, fmt.Errorf("%w — Model Runner stopped mid-reply; try: docker model status", ErrStreamInterrupted)
}
