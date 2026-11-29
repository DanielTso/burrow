package code

import (
	"fmt"
	"strings"
	"testing"
)

const example = "Here is the fix:\n```\ninternal/cart/total.go\n<<<<<<< SEARCH\n\tfor i := 1; i < len(items); i++ {\n=======\n\tfor i := 0; i < len(items); i++ {\n>>>>>>> REPLACE\n```\n"

func TestParseSingleBlock(t *testing.T) {
	bs := Parse(example)
	require(t, len(bs) == 1, bs)
	b := bs[0]
	require(t, b.Path == "internal/cart/total.go", b.Path)
	require(t, b.Search == "\tfor i := 1; i < len(items); i++ {\n", fmt.Sprintf("%q", b.Search))
	require(t, b.Replace == "\tfor i := 0; i < len(items); i++ {\n", fmt.Sprintf("%q", b.Replace))
}

func TestParseTwoBlocksAndJunk(t *testing.T) {
	reply := "a.go\n<<<<<<< SEARCH\nx\n=======\ny\n>>>>>>> REPLACE\nand also\n\n**`b.go`**\n<<<<<<<< SEARCH \nm\n ========\nn\no\n>>>>>>> REPLACE\nc.go\n<<<<<<< SEARCH\nq\n=======\n"
	bs := Parse(reply)
	require(t, len(bs) == 2, bs)
	require(t, bs[0].Path == "a.go" && bs[1].Path == "b.go", bs)
	require(t, bs[1].Search == "m\n" && bs[1].Replace == "n\no\n", bs[1])
}

func TestApplyExact(t *testing.T) {
	files := map[string]string{"f.go": "func f() int {\n\treturn 1\n}\n"}
	out, miss := Apply(files, []Block{{Path: "f.go", Search: "\treturn 1\n", Replace: "\treturn 2\n"}})
	require(t, len(miss) == 0, miss)
	require(t, out["f.go"] == "func f() int {\n\treturn 2\n}\n", out)
}

func TestApplyIndentFuzzy(t *testing.T) {
	files := map[string]string{"f.go": "func f() {\n\tif x {\n\t\ty()\n\t}\n}\n"}
	out, miss := Apply(files, []Block{{Path: "f.go", Search: "    if x {\n        y()\n", Replace: "    if !x {\n        y()\n"}})
	require(t, len(miss) == 0, miss)
	require(t, out["f.go"] == "func f() {\n\tif !x {\n\t\ty()\n\t}\n}\n", fmt.Sprintf("%q", out["f.go"]))
}

func TestApplyAmbiguous(t *testing.T) {
	files := map[string]string{"f.go": "a\nx := 1\nb\nx := 1\n"}
	out, miss := Apply(files, []Block{{Path: "f.go", Search: "x := 1\n", Replace: "x := 2\n"}})
	require(t, out == nil && len(miss) == 1 && miss[0].Reason == "matches 2 places", out, miss)
}

func TestApplyMissHasClosest(t *testing.T) {
	files := map[string]string{"f.go": "package f\n\nfunc total(items []int) int {\n\tfor i := 1; i < len(items); i++ {\n\t}\n}\n"}
	_, miss := Apply(files, []Block{{Path: "f.go", Search: "func total(items []int) int {\n\tfor j := 1; j < len(items); j++ {\n", Replace: "z\n"}})
	require(t, len(miss) == 1 && miss[0].Reason == "no match", miss)
	require(t, strings.Contains(miss[0].Closest, "func total(items []int) int {"), miss[0].Closest)
}

func TestApplyUnknownPath(t *testing.T) {
	_, miss := Apply(map[string]string{"f.go": "a\n"}, []Block{{Path: "other.go", Search: "a\n", Replace: "b\n"}})
	require(t, len(miss) == 1 && miss[0].Reason == "not one of the files you were given", miss)
}

func TestApplyWholeFile(t *testing.T) {
	small := strings.Repeat("l\n", 10)
	out, miss := Apply(map[string]string{"f.go": small}, []Block{{Path: "f.go", Search: "", Replace: "new\n"}})
	require(t, len(miss) == 0 && out["f.go"] == "new\n", out, miss)
	big := strings.Repeat("l\n", 41)
	_, miss = Apply(map[string]string{"f.go": big}, []Block{{Path: "f.go", Search: "", Replace: "new\n"}})
	require(t, len(miss) == 1 && miss[0].Reason == "whole-file replace is only allowed for files up to 40 lines", miss)
}

func TestApplyKeepsCRLF(t *testing.T) {
	files := map[string]string{"f.go": "a\r\nb\r\nc\r\n"}
	out, miss := Apply(files, []Block{{Path: "f.go", Search: "b\n", Replace: "B\nB2\n"}})
	require(t, len(miss) == 0 && out["f.go"] == "a\r\nB\r\nB2\r\nc\r\n", fmt.Sprintf("%q", out["f.go"]), miss)
}

func TestApplyIgnoresTrailingSpaceInReply(t *testing.T) {
	files := map[string]string{"f.go": "a\nb\nc\n"}
	out, miss := Apply(files, []Block{{Path: "f.go", Search: "b  \r\nc\t\n", Replace: "x\n"}})
	require(t, len(miss) == 0 && out["f.go"] == "a\nx\n", fmt.Sprintf("%q", out["f.go"]), miss)
}

func TestApplyLastLineNoNewline(t *testing.T) {
	files := map[string]string{"f.go": "a\nlast"}
	out, miss := Apply(files, []Block{{Path: "f.go", Search: "last\n", Replace: "LAST\n"}})
	require(t, len(miss) == 0 && out["f.go"] == "a\nLAST", fmt.Sprintf("%q", out["f.go"]), miss)
}

func TestApplySeveralBlocksInOrder(t *testing.T) {
	files := map[string]string{"f.go": "a\nb\n", "g.go": "x\n"}
	out, miss := Apply(files, []Block{
		{Path: "f.go", Search: "a\n", Replace: "A\n"},
		{Path: "f.go", Search: "A\nb\n", Replace: "AB\n"},
	})
	require(t, len(miss) == 0 && out["f.go"] == "AB\n" && len(out) == 1, out, miss)
}

func TestSameEdits(t *testing.T) {
	a := []Block{{Path: "f.go", Search: "a\n", Replace: "b\n"}}
	require(t, SameEdits(a, []Block{{Path: "f.go", Search: "a\n", Replace: "b\n"}}))
	require(t, !SameEdits(a, []Block{{Path: "f.go", Search: "a\n", Replace: "c\n"}}))
	require(t, !SameEdits(a, nil))
}
