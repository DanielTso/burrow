package code

import (
	"strings"
	"testing"
)

func countPrefix(d, p string) int {
	n := 0
	for _, l := range strings.Split(d, "\n") {
		if strings.HasPrefix(l, p) && !strings.HasPrefix(l, "---") && !strings.HasPrefix(l, "+++") {
			n++
		}
	}
	return n
}

func TestUnifiedOneLineChange(t *testing.T) {
	var before []string
	for i := 0; i < 20; i++ {
		before = append(before, "x"+strings.Repeat("y", i))
	}
	b := strings.Join(before, "\n") + "\n"
	a := strings.Replace(b, "xyyyyyyyyy\n", "\tfor i := 0; i < len(items); i++ {\n", 1)
	d := Unified("internal/cart/total.go", b, a)
	require(t, strings.HasPrefix(d, "--- a/internal/cart/total.go\n+++ b/internal/cart/total.go\n@@ -7,7 +7,7 @@\n"), d)
	require(t, countPrefix(d, "-") == 1 && countPrefix(d, "+") == 1 && countPrefix(d, " ") == 6, d)
	d = Unified("f", "a\nb\n", "a\nc\n")
	require(t, strings.Contains(d, "@@ -1,2 +1,2 @@\n a\n-b\n+c\n"), d)
}

func TestUnifiedNoNewlineAtEnd(t *testing.T) {
	d := Unified("f", "a\nlast", "a\nLAST")
	require(t, strings.Contains(d, "-last\n\\ No newline at end of file\n+LAST\n\\ No newline at end of file\n"), d)
	d = Unified("f", "a\nb", "a\nb\n")
	require(t, strings.Contains(d, "-b\n\\ No newline at end of file\n+b\n"), d)
}

func TestUnifiedNoChange(t *testing.T) {
	require(t, Unified("f", "a\nb\n", "a\nb\n") == "")
}

func TestUnifiedTwoHunks(t *testing.T) {
	var ls []string
	for i := 0; i < 30; i++ {
		ls = append(ls, string(rune('A'+i)))
	}
	b := strings.Join(ls, "\n") + "\n"
	a := strings.Replace(strings.Replace(b, "B\n", "b\n", 1), "\\\n", "z\n", 1)
	d := Unified("f", b, a)
	require(t, strings.Count(d, "@@ -") == 2, d)
}
