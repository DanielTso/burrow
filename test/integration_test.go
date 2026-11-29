//go:build integration

// Integration tests against the real Docker Model Runner on this machine.
// Run with: make integration   (needs ai/smollm2 pulled)
package test

import (
	"context"
	"strings"
	"testing"
	"time"

	"burrow/internal/code"
	"burrow/internal/dmr"
)

const model = "ai/smollm2"

func client(t *testing.T) *dmr.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base, err := dmr.Resolve(ctx, "", dmr.DefaultCandidates)
	if err != nil {
		t.Skip("no Model Runner:", err)
	}
	c := dmr.New(base)
	ms, err := c.ListModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.ID == model || strings.HasPrefix(m.ID, model+":") {
			return c
		}
	}
	t.Skip(model + " not pulled")
	return nil
}

func TestRealListModels(t *testing.T) {
	ms, err := client(t).ListModels(context.Background())
	if err != nil || len(ms) == 0 || ms[0].Params == "" {
		t.Fatal(ms, err)
	}
}

func TestRealConfigureContext(t *testing.T) {
	if err := client(t).Configure(context.Background(), dmr.ConfigureRequest{Model: model, ContextSize: 4096}); err != nil {
		t.Fatal(err)
	}
	// put it back to burrow's default
	client(t).Configure(context.Background(), dmr.ConfigureRequest{Model: model, ContextSize: 8192})
}

func TestRealStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var got strings.Builder
	u, err := client(t).Stream(ctx, dmr.ChatRequest{Model: model, MaxTokens: 20,
		Messages: []dmr.Message{{Role: "user", Content: "say hi"}}}, func(d dmr.Delta) { got.WriteString(d.Content) })
	if err != nil || strings.TrimSpace(got.String()) == "" {
		t.Fatal(got.String(), err)
	}
	if u.CompletionTokens == 0 {
		t.Log("note: DMR returned no usage numbers")
	}
}

func TestRealContextSize(t *testing.T) {
	c := client(t)
	n, err := c.ContextSize(context.Background(), model)
	if err != nil || n != 8192 { // TestRealConfigureContext leaves it at 8192
		t.Fatal(n, err)
	}
}

// The /code system prompt on the real server. smollm2's tokenizer isn't
// qwen's, so the unit test (chars/3) is the gate; this number is logged.
func TestRealSystemPromptTokens(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req := code.Request(model, []dmr.Message{{Role: "user", Content: "hi"}})
	req.MaxTokens = 5
	u, err := client(t).Stream(ctx, req, func(dmr.Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("system prompt + \"hi\": %d prompt tokens", u.PromptTokens)
	if u.PromptTokens-10 > 1000 {
		t.Fatalf("system prompt is ~%d tokens", u.PromptTokens-10)
	}
}
