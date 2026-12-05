package code

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func suggestWS(t *testing.T, files map[string]string) *Workspace {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		writeFile(t, filepath.Join(dir, p), c, 0o644)
	}
	return openWS(t, dir)
}

func TestSuggestRanksByRareWords(t *testing.T) {
	ws := suggestWS(t, map[string]string{
		"effort.go":  "package chat\nfunc ParseEffort(s string) {}\n",
		"session.go": "package chat\n// effort is passed through\nfunc Send() {}\n",
		"other.go":   "package chat\nfunc Unrelated() {}\n",
	})
	got, err := Suggest(ws, "ParseEffort rejects high effort", 3)
	require(t, err == nil && slices.Equal(got, []string{"effort.go", "session.go"}), got, err)
}

func TestSuggestSkips(t *testing.T) {
	big := "package big\n// parseeffort\n" + strings.Repeat("x", 4*maxFileTokens)
	ws := suggestWS(t, map[string]string{
		"chat/effort.go":      "package chat\nfunc ParseEffort() {}\n",
		"chat/effort_test.go": "package chat\nfunc TestParseEffort() { ParseEffort() }\n",
		"README.md":           "ParseEffort ParseEffort ParseEffort\n",
		".git/HEAD":           "ParseEffort\n",
		".hidden/x.go":        "ParseEffort\n",
		"vendor/v.go":         "ParseEffort\n",
		"node_modules/m.js":   "ParseEffort\n",
		"big.go":              big,
		"blob.bin":            "ParseEffort\x00\x01",
	})
	require(t, os.Symlink(filepath.Join(ws.Dir(), "chat/effort.go"), filepath.Join(ws.Dir(), "link.go")) == nil)
	got, err := Suggest(ws, "ParseEffort is broken", 3)
	require(t, err == nil && slices.Equal(got, []string{"chat/effort.go"}), got, err)
}

func TestSuggestNoMatch(t *testing.T) {
	ws := suggestWS(t, map[string]string{"a.go": "package a\n"})
	got, err := Suggest(ws, "the zebra stripes", 3)
	require(t, err == nil && len(got) == 0, got, err)
	got, err = Suggest(ws, "it is", 3)
	require(t, err == nil && len(got) == 0, "no words worth searching", got, err)
}
