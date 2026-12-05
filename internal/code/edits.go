package code

import (
	"fmt"
	"maps"
	"path"
	"strings"
)

// Block is one SEARCH/REPLACE edit from the model.
type Block struct{ Path, Search, Replace string }

// Miss is a block that couldn't be applied, and why.
type Miss struct {
	Block   Block
	Reason  string
	Closest string // the file's lines nearest to the SEARCH, for the retry
}

const wholeFileMax = 40

func marker(line string, ch byte, word string) bool {
	t := strings.TrimSpace(line)
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	return n >= 5 && strings.TrimSpace(t[n:]) == word
}

func isFence(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")
}

// Parse reads the edit blocks out of a reply, ignoring prose and fences
// around them. An unterminated block is dropped.
func Parse(reply string) []Block {
	var out []Block
	var cur Block
	var buf strings.Builder
	state, lastPath := 0, "" // 0 outside, 1 search, 2 replace
	for _, line := range strings.Split(reply, "\n") {
		switch state {
		case 0:
			if marker(line, '<', "SEARCH") {
				cur, state = Block{Path: lastPath}, 1
				buf.Reset()
			} else if strings.TrimSpace(line) != "" && !isFence(line) {
				lastPath = strings.Trim(strings.TrimSpace(line), " `*")
			}
		case 1:
			if marker(line, '=', "") {
				cur.Search, state = buf.String(), 2
				buf.Reset()
			} else {
				buf.WriteString(line + "\n")
			}
		case 2:
			if marker(line, '>', "REPLACE") {
				cur.Replace, state = buf.String(), 0
				out = append(out, cur)
				lastPath = ""
			} else {
				buf.WriteString(line + "\n")
			}
		}
	}
	return out
}

// trimPath drops the space and trailing punctuation that cling to a path
// written in a sentence, by the owner ("@a.go,") or by the model.
func trimPath(p string) string { return strings.TrimRight(strings.TrimSpace(p), ",.;:") }

func cleanPath(p string) string { return path.Clean(trimPath(p)) }

// SameEdits reports whether two replies asked for the same edits.
func SameEdits(a, b []Block) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if cleanPath(a[i].Path) != cleanPath(b[i].Path) || a[i].Search != b[i].Search || a[i].Replace != b[i].Replace {
			return false
		}
	}
	return true
}

// splitLines splits text into lines with "\r" removed, without the final
// empty element a trailing newline leaves.
func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func leading(s string) string { return s[:len(s)-len(strings.TrimLeft(s, " \t"))] }

func width(ind string) int {
	w := 0
	for _, c := range ind {
		if c == '\t' {
			w += 4
		} else {
			w++
		}
	}
	return w
}

func usesTabs(fileIndent string, lines []string) bool {
	if fileIndent != "" {
		return strings.Contains(fileIndent, "\t")
	}
	for _, l := range lines {
		if ind := leading(l); ind != "" && strings.TrimSpace(l) != "" {
			return strings.HasPrefix(ind, "\t")
		}
	}
	return false
}

// reindent moves a replacement line by the indentation difference between the
// SEARCH and the file, written in the file's style (tabs or spaces).
func reindent(line string, delta int, tabs bool) string {
	if strings.TrimSpace(line) == "" {
		return line
	}
	w := max(width(leading(line))+delta, 0)
	ind := strings.Repeat(" ", w)
	if tabs {
		ind = strings.Repeat("\t", w/4) + strings.Repeat(" ", w%4)
	}
	return ind + strings.TrimLeft(line, " \t")
}

func windows(file, search []string, key func(string) string) []int {
	var hits []int
	for i := 0; i+len(search) <= len(file); i++ {
		ok := true
		for j := range search {
			if key(file[i+j]) != key(search[j]) {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, i)
		}
	}
	return hits
}

func closest(file, search []string) string {
	n := min(len(search), len(file))
	best, at := 0, -1
	for i := 0; i+n <= len(file); i++ {
		score := 0
		for j := 0; j < n; j++ {
			if s := strings.TrimSpace(search[j]); s != "" && s == strings.TrimSpace(file[i+j]) {
				score++
			}
		}
		if score > best {
			best, at = score, i
		}
	}
	if at < 0 {
		return ""
	}
	return strings.Join(file[at:at+min(n, 20)], "\n")
}

// applyOne applies b to content, or says why it can't.
func applyOne(content string, b Block) (string, string, string) {
	crlf := strings.Contains(content, "\r\n")
	final := strings.HasSuffix(content, "\n")
	lines := splitLines(content)
	repl := splitLines(b.Replace)
	var out []string
	if strings.TrimSpace(b.Search) == "" {
		if len(lines) > wholeFileMax {
			return "", "whole-file replace is only allowed for files up to 40 lines", ""
		}
		out = repl
		if content == "" {
			final = strings.HasSuffix(b.Replace, "\n")
		}
	} else {
		search := splitLines(b.Search)
		right := func(s string) string { return strings.TrimRight(s, " \t") }
		hits := windows(lines, search, right)
		fuzzy := false
		if len(hits) == 0 {
			hits, fuzzy = windows(lines, search, strings.TrimSpace), true
		}
		switch {
		case len(hits) == 0:
			return "", "no match", closest(lines, search)
		case len(hits) > 1:
			return "", fmt.Sprintf("matches %d places", len(hits)), ""
		}
		at := hits[0]
		if fuzzy {
			k := 0
			for k < len(search)-1 && strings.TrimSpace(search[k]) == "" {
				k++
			}
			fileInd := leading(lines[at+k])
			delta := width(fileInd) - width(leading(search[k]))
			tabs := usesTabs(fileInd, lines)
			for i := range repl {
				repl[i] = reindent(repl[i], delta, tabs)
			}
		}
		out = append(append(append([]string{}, lines[:at]...), repl...), lines[at+len(search):]...)
	}
	eol := "\n"
	if crlf {
		eol = "\r\n"
	}
	s := strings.Join(out, eol)
	if final && len(out) > 0 {
		s += eol
	}
	return s, "", ""
}

// Apply applies the blocks in order to files, which are keyed by clean
// relative paths (as Workspace.Rel returns them). It returns the new content
// of each changed file, or every miss (and then nothing is applied).
func Apply(files map[string]string, blocks []Block) (map[string]string, []Miss) {
	cur := maps.Clone(files)
	var misses []Miss
	for _, b := range blocks {
		p := cleanPath(b.Path)
		content, ok := cur[p]
		if !ok {
			misses = append(misses, Miss{Block: b, Reason: "not one of the files you were given"})
			continue
		}
		next, reason, near := applyOne(content, b)
		if reason != "" {
			misses = append(misses, Miss{Block: b, Reason: reason, Closest: near})
			continue
		}
		cur[p] = next
	}
	if len(misses) > 0 {
		return nil, misses
	}
	out := map[string]string{}
	for p, c := range files {
		if n := cur[p]; n != c {
			out[p] = n
		}
	}
	return out, nil
}
