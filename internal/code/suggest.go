package code

import (
	"bytes"
	"io/fs"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"

	"burrow/internal/chat"
)

// maxSuggestFiles bounds the walk, so a huge tree can't stall the prompt.
const maxSuggestFiles = 5000

var wordRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{2,}`)

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields("the and not but all only instead still for with from its this that are into than should when") {
		stopWords[w] = true
	}
}

// taskWords are the words of a task worth searching for: identifiers and
// words of 3+ letters, lowercased, without common English words.
func taskWords(task string) []string {
	var ws []string
	for _, w := range wordRe.FindAllString(task, -1) {
		w = strings.ToLower(w)
		if !stopWords[w] && !slices.Contains(ws, w) {
			ws = append(ws, w)
		}
	}
	return ws
}

// skipped reports a file Suggest doesn't rank by its name: tests (Go,
// JS/TS and Python styles) and prose, which mentions everything and
// crowded the source out of the top 3 when it was ranked.
func skipped(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".txt", ".rst":
		return true
	}
	return strings.HasSuffix(name, "_test.go") || strings.Contains(name, ".test.") ||
		strings.Contains(name, ".spec.") || strings.HasPrefix(name, "test_")
}

// Suggest ranks the workspace's files by how well they match the words of
// task, for a /code request that names no file, and returns up to n paths,
// best first. A word found in fewer files weighs more. It returns none when
// no file shares a word with the task. Files /code couldn't take (too big,
// binary), tests, prose, and hidden, vendor and node_modules directories
// are skipped. On burrow's own 10 /code benchmark bugs, the right file was
// in the top 3 for 10 when the task named the function, and 7 when it only
// described the symptom.
func Suggest(w *Workspace, task string, n int) ([]string, error) {
	words := taskWords(task)
	if len(words) == 0 {
		return nil, nil
	}
	type file struct{ path, text string }
	var files []file
	fsys := w.root.FS()
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable entry is skipped, not fatal
		}
		name := d.Name()
		if d.IsDir() {
			if p != "." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if len(files) >= maxSuggestFiles {
			return fs.SkipAll
		}
		if !d.Type().IsRegular() || skipped(name) {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > 4*maxFileTokens {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil || bytes.IndexByte(b, 0) >= 0 || chat.EstimateTokens(string(b)) > maxFileTokens {
			return nil
		}
		files = append(files, file{p, strings.ToLower(string(b))})
		return nil
	})
	if err != nil {
		return nil, err
	}

	df := map[string]int{}
	for _, f := range files {
		for _, w := range words {
			if strings.Contains(f.text, w) {
				df[w]++
			}
		}
	}
	type scored struct {
		path  string
		score float64
	}
	var ranked []scored
	for _, f := range files {
		s := 0.0
		for _, w := range words {
			if df[w] > 0 {
				s += math.Log(1+float64(len(files))/float64(df[w])) * float64(min(strings.Count(f.text, w), 3))
			}
		}
		if s > 0 {
			ranked = append(ranked, scored{f.path, s})
		}
	}
	slices.SortStableFunc(ranked, func(a, b scored) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	var out []string
	for _, r := range ranked[:min(n, len(ranked))] {
		out = append(out, r.path)
	}
	return out, nil
}
