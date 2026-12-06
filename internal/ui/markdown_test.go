package ui

import (
	"regexp"
	"strings"
	"testing"
)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

func plain(s string) string { return ansiRe.ReplaceAllString(s, "") }

func TestMathBecomesReadable(t *testing.T) {
	for in, want := range map[string]string{
		`So \(13 \times 17 = 221\).`:               `So 13 × 17 = 221.`,
		`$$x^2 + \frac{a}{b}$$`:                    `x² + a/b`,
		`\(\sqrt{2} \approx 1.414\)`:               `√2 ≈ 1.414`,
		`\(\frac{1+x}{2}\)`:                        `(1+x)/2`,
		`$\alpha_1 \le \beta^{10}$`:                `α₁ ≤ β¹⁰`,
		`\[\text{speed} = \frac{d}{t}\]`:           `speed = d/t`,
		`\(x^{n+1}\) and \(a_{ij}\)`:               `xⁿ⁺¹ and a_(ij)`,
		`\(\left( a \cdot b \right) \div c\)`:      `( a · b ) ÷ c`,
		`\(90^\circ\), \(\pi r^2\), \(\infty\)`:    `90°, π r², ∞`,
		`\(\sum_{i=1}^{n} i\)`:                     `∑ᵢ₌₁ⁿ i`,
		`It costs $5 and $10 at most.`:             `It costs $5 and $10 at most.`,
		"keep `\\(x\\)` and `$a_b$` as code":       "keep `\\(x\\)` and `$a_b$` as code",
		"```\n\\frac{a}{b}\n```":                   "```\n\\frac{a}{b}\n```",
		"line one\n\n$$\nE = mc^2\n$$\n\nline two": "line one\n\nE = mc²\n\nline two",
		`\(\unknowncmd{y}\)`:                       `unknowncmd y`,
	} {
		got := ReadableMath(in)
		if got != want {
			t.Errorf("ReadableMath(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

const wideTable = "| Model | Size | Strengths | Weaknesses |\n|---|---|---|---|\n| gpt-oss | 20B | Strong reasoning, tool use, long answers | Slow on small machines, needs lots of memory |\n| qwen3 | 4B | Fast, thinks, good at **code** | Shorter knowledge, can ramble |"

func TestTableThatFitsKeepsWholeHeaders(t *testing.T) {
	out, err := GlamourRenderer("dark", func() int { return 120 })(wideTable)
	require(t, err == nil, err)
	p := plain(out)
	require(t, strings.Contains(p, "Size") && !strings.Contains(p, "Si…"), "header cut:\n", p)
	require(t, strings.Contains(p, "│") && strings.Contains(p, "Strong reasoning, tool use, long answers"), p)
	require(t, strings.Contains(p, "good at code") && !strings.Contains(p, "**"), "inline markers left:\n", p)
}

func TestTableTooWideBecomesRecords(t *testing.T) {
	out, err := GlamourRenderer("dark", func() int { return 44 })(wideTable)
	require(t, err == nil, err)
	p := plain(out)
	require(t, !strings.Contains(p, "│"), "still a squeezed table:\n", p)
	require(t, strings.Contains(p, "gpt-oss") && strings.Contains(p, "Size: 20B"), p)
	for _, w := range strings.Fields("Strong reasoning, tool use, long answers Slow on small machines, needs lots of memory") {
		require(t, strings.Contains(p, w), "word broken or lost:", w, "\n", p)
	}
	for _, l := range strings.Split(p, "\n") {
		require(t, len([]rune(l)) <= 44, "line wider than the screen:", l)
	}
}

func TestRenderDocumentHandlesEveryBlock(t *testing.T) {
	doc := "# Notes\n\nSome **bold** text with \\(a \\times b\\).\n\n" + wideTable + "\n\n```go\nfunc main() {}\n```\n"
	out := RenderDocument(GlamourRenderer("dark", func() int { return 120 }), doc)
	p := plain(out)
	for _, want := range []string{"Notes", "bold", "a × b", "Strengths", "func main() {}"} {
		require(t, strings.Contains(p, want), "missing", want, "\n", p)
	}
	require(t, !strings.Contains(p, "**") && !strings.Contains(p, "```"), "raw markdown left:\n", p)
}

// gpt-oss puts lists in cells as "• a<br>• b": each item gets its own line.
func TestCellListsKeepTheirLines(t *testing.T) {
	tbl := "| Model | Strengths |\n|---|---|\n| gpt-oss | • Open weights<br>• Good reasoning that goes on for quite a while<br>• Tools |"
	out, _ := GlamourRenderer("dark", func() int { return 50 })(tbl)
	p := plain(out)
	require(t, strings.Contains(p, "Strengths:\n") || strings.Contains(p, "Strengths: • Open weights\n"), p)
	n := 0
	for _, l := range strings.Split(p, "\n") {
		if strings.Contains(l, "•") {
			n++
		}
	}
	require(t, n == 3, "items not on their own lines:\n", p)
}

func TestMathSpacingCollapses(t *testing.T) {
	got := ReadableMath(`\(A \;=\; \pi r^{2} \,=\, 9\pi\)`)
	require(t, got == "A = π r² = 9π", got)
}

func TestTableCellsKeepCodeAndEscapedPipes(t *testing.T) {
	tbl := "| Command | What |\n|---|---|\n| `ps aux \\| grep x` | find a process |\n| `__init__` | a | b \\| c |"
	h, rows, ok := parseTable(tbl)
	require(t, ok && len(h) == 2, h)
	require(t, rows[0][0] == "ps aux | grep x", rows[0])
	tbl2 := "| Cmd | What |\n|---|---|\n| `ps aux | grep x` | find it |"
	_, rows, _ = parseTable(tbl2)
	require(t, len(rows[0]) == 2 && rows[0][0] == "ps aux | grep x", "pipe in a code span split the cell:", rows[0])
	_, rows, _ = parseTable("| A |\n|---|\n| `__init__` |")
	require(t, rows[0][0] == "__init__", rows[0])
}

func TestHeaderOnlyTableStillShows(t *testing.T) {
	out, _ := GlamourRenderer("dark", func() int { return 30 })("| A very long header | another long header here |\n|---|---|")
	require(t, strings.Contains(plain(out), "A very long header"), "header lost:", out)
}

func TestMathEdgeCases(t *testing.T) {
	for in, want := range map[string]string{
		`see \[1\] and \[2\]`:                  `see [1] and [2]`,
		"text\n\n    grep '\\[error\\]' log\n": "text\n\n    grep '\\[error\\]' log\n",
		"~~~\n```\n\\(x^2\\)\n~~~":             "~~~\n```\n\\(x^2\\)\n~~~",
		`\(x^\)`:                               `x^`,
	} {
		require(t, ReadableMath(in) == want, "in", in, "got", ReadableMath(in))
	}
}

// Code blocks get a frame with their language, and keep their lines.
func TestCodeBlocksGetAFrame(t *testing.T) {
	out, err := GlamourRenderer("dark", func() int { return 80 })("```go\npackage main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n```")
	require(t, err == nil, err)
	p := plain(out)
	require(t, strings.Contains(p, "╭─ go ") && strings.Contains(p, "╰─"), "no frame:\n", p)
	require(t, strings.Contains(p, "│ func main() {") && strings.Contains(p, `│     println("hi")`), "code lines lost:\n", p)
	require(t, !strings.Contains(p, "```"), "fence left:\n", p)
	require(t, strings.Contains(out, "\x1b["), "no colours")
	for _, l := range strings.Split(p, "\n") {
		require(t, len([]rune(l)) <= 80, "wider than the screen:", l)
	}
}

func TestLongCodeLinesWrapInsideTheFrame(t *testing.T) {
	out, _ := GlamourRenderer("dark", func() int { return 40 })("```\n" + strings.Repeat("x", 100) + "\n```")
	for _, l := range strings.Split(plain(out), "\n") {
		require(t, len([]rune(l)) <= 40, "wider than the screen:", l)
	}
}
