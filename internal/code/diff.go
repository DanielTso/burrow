package code

import (
	"fmt"
	"strings"
)

type op struct {
	kind byte // ' ', '-', '+'
	a, b int  // line index in before / after (the one that applies)
}

// Unified is a unified diff of before → after with 3 lines of context, or ""
// when they are equal.
func Unified(path, before, after string) string {
	if before == after {
		return ""
	}
	a, b := diffLines(before), diffLines(after)
	noNLa, noNLb := before != "" && !strings.HasSuffix(before, "\n"), after != "" && !strings.HasSuffix(after, "\n")
	// The last lines differ in their newline: make them unequal so they show.
	key := func(s []string, i int, noNL bool) string {
		if noNL && i == len(s)-1 {
			return s[i] + "\x00"
		}
		return s[i]
	}
	n, m := len(a), len(b)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if key(a, i, noNLa) == key(b, j, noNLb) {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var ops []op
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && key(a, i, noNLa) == key(b, j, noNLb):
			ops = append(ops, op{' ', i, j})
			i, j = i+1, j+1
		case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
			ops = append(ops, op{'-', i, j})
			i++
		default:
			ops = append(ops, op{'+', i, j})
			j++
		}
	}

	var out strings.Builder
	out.WriteString("--- a/" + path + "\n+++ b/" + path + "\n")
	const ctx = 3
	for k := 0; k < len(ops); {
		if ops[k].kind == ' ' {
			k++
			continue
		}
		// A hunk: from ctx lines before this change to ctx lines after the
		// last change that is within 2*ctx of the next one.
		start := max(k-ctx, 0)
		end := k
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run == len(ops) || run-end > 2*ctx {
				end = min(end+ctx, len(ops))
				break
			}
			end = run
		}
		hunk := ops[start:end]
		aStart, bStart, aLen, bLen := hunk[0].a, hunk[0].b, 0, 0
		for _, o := range hunk {
			if o.kind != '+' {
				aLen++
			}
			if o.kind != '-' {
				bLen++
			}
		}
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", rng(aStart, aLen), rng(bStart, bLen))
		for _, o := range hunk {
			line, last, noNL := a, n-1, noNLa
			idx := o.a
			if o.kind == '+' {
				line, last, noNL, idx = b, m-1, noNLb, o.b
			}
			out.WriteString(string(o.kind) + line[idx] + "\n")
			if noNL && idx == last {
				out.WriteString("\\ No newline at end of file\n")
			}
		}
		k = end
	}
	return out.String()
}

func rng(start, n int) string {
	if n == 0 {
		return fmt.Sprintf("%d,0", start)
	}
	return fmt.Sprintf("%d,%d", start+1, n)
}

func diffLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
