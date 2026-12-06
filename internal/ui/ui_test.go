package ui

import (
	"bytes"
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

// --- SplitBlocks ---

func TestSplitBlocksParagraphs(t *testing.T) {
	d, r, f := SplitBlocks("a\nb\n\nc", false)
	require(t, len(d) == 1 && d[0] == "a\nb\n\n" && r == "c" && !f, d, r, f)
}

func TestSplitBlocksFenceKeepsBlankLines(t *testing.T) {
	d, r, f := SplitBlocks("```go\nx\n\ny\n```\nz", false)
	require(t, len(d) == 1 && d[0] == "```go\nx\n\ny\n```\n" && r == "z" && !f, d, r, f)
}

func TestSplitBlocksFenceAfterParagraphLine(t *testing.T) {
	d, r, _ := SplitBlocks("Use du:\n```sh\ndu\n```\n", false)
	require(t, len(d) == 1 && strings.HasSuffix(d[0], "```\n") && r == "", d, r)
}

func TestSplitBlocksAcrossChunks(t *testing.T) {
	var done []string
	rest, in := "", false
	for _, c := range []string{"``", "`\nx\n", "\n", "```\n"} {
		var d []string
		d, rest, in = SplitBlocks(rest+c, in)
		done = append(done, d...)
	}
	require(t, len(done) == 1 && done[0] == "```\nx\n\n```\n" && rest == "" && !in, done, rest, in)
}

func TestSplitBlocksTildeAndIndentedFence(t *testing.T) {
	d, _, f := SplitBlocks("   ~~~\na\n\nb\n   ~~~\n", false)
	require(t, len(d) == 1 && !f, d)
}

// --- StreamRenderer ---

func newTerm(rich bool, h int) (Term, *bytes.Buffer) {
	var b bytes.Buffer
	return Term{Out: &b, Rich: rich, Width: func() int { return 80 }, Height: func() int { return h }}, &b
}

func TestRendererPlainPassthrough(t *testing.T) {
	tm, b := newTerm(false, 40)
	r := NewStreamRenderer(tm, func(s string) (string, error) { t.Fatal("render called in plain mode"); return "", nil })
	in := "Hello\n\n```go\nx\n```\nbye"
	for _, c := range strings.SplitAfter(in, "\n") {
		r.Write(c)
	}
	r.Close()
	require(t, b.String() == in+"\n", b.String())
}

func TestRendererReplacesShortBlock(t *testing.T) {
	tm, b := newTerm(true, 40)
	r := NewStreamRenderer(tm, func(s string) (string, error) { return strings.ToUpper(s), nil })
	r.Write("hello\n\n")
	r.Close()
	out := b.String()
	require(t, strings.Contains(out, "\x1b[J") && strings.Contains(out, "HELLO"), out)
	require(t, strings.Index(out, "hello") < strings.Index(out, "\x1b[J"), out)
}

func TestSplitBlocksUnclosedFenceFlushedOnClose(t *testing.T) {
	tm, b := newTerm(true, 40)
	calls := 0
	r := NewStreamRenderer(tm, func(s string) (string, error) { calls++; return "R:" + s, nil })
	r.Write("```\ncode")
	r.Close()
	require(t, calls == 1 && strings.Count(b.String(), "R:```\ncode") == 1, calls, b.String())
}

func TestRendererTallBlockNotReprinted(t *testing.T) {
	tm, b := newTerm(true, 5)
	r := NewStreamRenderer(tm, func(s string) (string, error) { t.Fatal("tall block must not be re-rendered"); return "", nil })
	r.Write(strings.Repeat("line\n", 10) + "\n")
	r.Close()
	require(t, strings.Count(b.String(), "line") == 10 && !strings.Contains(b.String(), "\x1b[J"), b.String())
}

func TestRendererRenderErrorKeepsRaw(t *testing.T) {
	tm, b := newTerm(true, 40)
	r := NewStreamRenderer(tm, func(s string) (string, error) { return "", bytes.ErrTooLarge })
	r.Write("hello\n\n")
	r.Close()
	require(t, strings.Count(b.String(), "hello") == 1, b.String())
}

func TestUpRowsCountsWrapping(t *testing.T) {
	require(t, upRows("ab\ncd\n", 80) == 2)
	require(t, upRows(strings.Repeat("x", 100)+"\n", 80) == 2)
	require(t, upRows("ab\ncd", 80) == 1)
}

func TestUpRowsTabsAndExactWidth(t *testing.T) {
	require(t, upRows("\t"+strings.Repeat("x", 75)+"\n", 80) == 2, upRows("\t"+strings.Repeat("x", 75)+"\n", 80))
	require(t, upRows(strings.Repeat("x", 80), 80) == 0, upRows(strings.Repeat("x", 80), 80))
	require(t, upRows(strings.Repeat("x", 81), 80) == 1, upRows(strings.Repeat("x", 81), 80))
	require(t, upRows("ab\tc", 80) == 0)
}

// --- widgets ---

func TestProgressLine(t *testing.T) {
	s := ProgressLine(50, 100, 40)
	require(t, strings.Contains(s, "50%"), s)
	require(t, strings.Contains(ProgressLine(1288490188, 3113851290, 40), "1.2/2.9 GB"), ProgressLine(1288490188, 3113851290, 40))
	require(t, !strings.Contains(ProgressLine(5, 0, 40), "NaN"))
}

func TestThinkingLine(t *testing.T) {
	require(t, ThinkingLine(12*time.Second, 340) == "▸ thought for 12s — /think to view", ThinkingLine(12*time.Second, 340))
}

func TestOSC52(t *testing.T) {
	var b bytes.Buffer
	OSC52(&b, "hi")
	require(t, b.String() == "\x1b]52;c;aGk=\a", b.String())
}

func TestStatusBarPlainText(t *testing.T) {
	s := StatusBar(Term{Rich: false}, "ai/qwen3:4b", "thinking · budget 2048", true, 0, 0, false, "/home/u/proj")
	require(t, s == "qwen3:4b · thinking · budget 2048 · memory on · /home/u/proj", s)
}

func TestGlamourRendersRealMarkdown(t *testing.T) {
	r := GlamourRenderer("dark", func() int { return 80 })
	out, err := r("Use **du**:\n\n```sh\ndu -ah . | sort -rh\n```\n")
	require(t, err == nil && strings.Contains(out, "du -ah") && strings.Contains(out, "\x1b["), out, err)
}

func TestStyleFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	require(t, styleFromEnv(env(nil)) == "dark")
	require(t, styleFromEnv(env(map[string]string{"COLORFGBG": "0;15"})) == "light")
	require(t, styleFromEnv(env(map[string]string{"COLORFGBG": "15;0"})) == "dark")
	require(t, styleFromEnv(env(map[string]string{"COLORFGBG": "0;15", "GLAMOUR_STYLE": "dark"})) == "dark")
}

func TestSpinnerNoopWhenPlain(t *testing.T) {
	tm, b := newTerm(false, 40)
	stop := Spinner(tm, func() string { return "x" })
	time.Sleep(150 * time.Millisecond)
	stop()
	require(t, b.Len() == 0, b.String())
}

func TestDiffColoursKeepTabs(t *testing.T) {
	tm := Term{Rich: true}
	if got := tm.Added("+\tx"); !strings.Contains(got, "+\tx") {
		t.Fatalf("%q", got)
	}
	if got := tm.Removed("-\tx"); !strings.Contains(got, "-\tx") {
		t.Fatalf("%q", got)
	}
}

func TestWarnIsErrWithoutTheCross(t *testing.T) {
	plain, rich := Term{}, Term{Rich: true}
	require(t, plain.Warn("too big") == "too big" && plain.Err("x") == "✗ x", plain.Warn("too big"))
	require(t, strings.Contains(rich.Warn("too big"), "too big") && !strings.Contains(rich.Warn("too big"), "✗"), rich.Warn("too big"))
}

// Matched words stand out: brackets in plain mode, so they survive pipes
// and screen readers, and never leak the raw marker bytes.
func TestHighlightPlain(t *testing.T) {
	got := Highlight(Term{}, "the \x02Vulkan\x03 driver \x02crashed\x03")
	require(t, got == "the [Vulkan] driver [crashed]", got)
}

func TestHighlightRich(t *testing.T) {
	got := Highlight(Term{Rich: true}, "a \x02b\x03 c")
	require(t, strings.Contains(got, "b") && !strings.ContainsAny(got, "\x02\x03") && !strings.Contains(got, "[b]"), got)
}

func TestFmtTokens(t *testing.T) {
	for n, want := range map[int]string{0: "0", 850: "850", 1023: "1023", 2150: "2.1k", 8192: "8k", 16384: "16k", 131072: "128k"} {
		require(t, fmtTokens(n) == want, n, fmtTokens(n))
	}
}

func TestStatusBarContextUse(t *testing.T) {
	s := StatusBar(Term{}, "ai/qwen3:4b", "≈1536 tokens · temp 0.6", true, 2150, 8192, false, "~/proj")
	require(t, s == "qwen3:4b · ≈1536 tokens · temp 0.6 · memory on · 2.1k / 8k used · ~/proj", s)
	s = StatusBar(Term{}, "m", "d", true, 900, 8192, true, "~")
	require(t, strings.Contains(s, "≈900 / 8k used"), s)
	s = StatusBar(Term{}, "m", "d", true, 900, 0, false, "~")
	require(t, !strings.Contains(s, "used"), s)
	full := StatusBar(Term{Rich: true}, "m", "d", true, 7000, 8192, false, "~")
	calm := StatusBar(Term{Rich: true}, "m", "d", true, 6000, 8192, false, "~")
	require(t, strings.Contains(full, Term{Rich: true}.Warn("6.8k / 8k used")) && !strings.Contains(calm, Term{Rich: true}.Warn("5.9k / 8k used")), full, calm)
}
