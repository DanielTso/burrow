package code

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"burrow/internal/chat"
	"burrow/internal/dmr"
)

func TestSystemPromptBudget(t *testing.T) {
	n := chat.EstimateTokens(SystemPrompt)
	t.Logf("system prompt ~%d tokens (chars/3)", n)
	if n > 600 {
		t.Logf("over the 600 target")
	}
	require(t, n <= 1000, n)
}

func TestSystemPromptIsFixed(t *testing.T) {
	require(t, !strings.Contains(SystemPrompt, "%"))
	require(t, !regexp.MustCompile(`20\d\d-`).MatchString(SystemPrompt))
	low := strings.ToLower(SystemPrompt)
	for _, w := range []string{"burrow", "qwen", "/home"} {
		require(t, !strings.Contains(low, w), w)
	}
	a, b := Request("a", nil), Request("b", nil)
	require(t, a.Messages[0].Content == b.Messages[0].Content && a.Messages[0].Content == SystemPrompt)
	bs := Parse(SystemPrompt)
	require(t, len(bs) == 2 && bs[1].Path == "pkg/example.go", "the format and the example in the prompt should parse", bs)
}

func TestUserMessageOrderAndNoLineNumbers(t *testing.T) {
	m := UserMessage([]File{{Path: "a/x.go", Content: "package a\n\nfunc X() {}\n"}, {Path: "b.py", Content: "print(1)\n"}}, "fix it")
	ti := strings.Index(m, "Task: fix it")
	require(t, ti > 0 && strings.Index(m, "func X() {}") < ti && strings.Index(m, "print(1)") < ti, m)
	require(t, strings.Contains(m, "a/x.go\n```go\n") && strings.Contains(m, "b.py\n```py\n"), m)
	require(t, !regexp.MustCompile(`(?m)^\d+[:|]`).MatchString(m), m)
}

func TestRequestSettings(t *testing.T) {
	r := Request("m", []dmr.Message{{Role: "user", Content: "hi"}})
	require(t, r.ChatTemplateKwargs["enable_thinking"] == false, r.ChatTemplateKwargs)
	require(t, r.ChatTemplateKwargs["reasoning_effort"] == "low", "gpt-oss ignores enable_thinking:", r.ChatTemplateKwargs)
	require(t, r.Temperature != nil && *r.Temperature == 0.2 && r.MaxTokens == 700, r)
	require(t, r.Model == "m" && len(r.Messages) == 2 && r.Messages[0].Role == "system" && r.Messages[1].Content == "hi", r.Messages)
}

func TestTrimCheckOutput(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	out := TrimCheckOutput(b.String())
	require(t, strings.HasPrefix(out, "line 141\n") && strings.HasSuffix(strings.TrimSpace(out), "line 200"), out[:20])
	b.Reset()
	for i := 0; i < 10; i++ {
		b.WriteString(strings.Repeat(string(rune('a'+i)), 1000) + "\n")
	}
	out = TrimCheckOutput(b.String())
	require(t, len(out) <= 4500 && strings.HasSuffix(strings.TrimSpace(out), strings.Repeat("j", 1000)), len(out))
}

func TestMissAndRepairMessages(t *testing.T) {
	m := MissMessage([]Miss{{Block: Block{Path: "f.go", Search: "x\n"}, Reason: "no match", Closest: "y"}})
	require(t, strings.Contains(m, "f.go") && strings.Contains(m, "no match") && strings.Contains(m, "x\n") && strings.Contains(m, "y"), m)
	require(t, strings.HasSuffix(m, "Reply with corrected blocks for these only."), m)
	r := RepairMessage("boom")
	require(t, strings.HasPrefix(r, "Your edit was applied. The check failed:\n") && strings.Contains(r, "boom") &&
		strings.HasSuffix(r, "\nFix it with SEARCH/REPLACE blocks against the files above."), r)
	require(t, strings.HasPrefix(NoBlocksMessage, "Reply only with SEARCH/REPLACE blocks in the format shown."))
}
