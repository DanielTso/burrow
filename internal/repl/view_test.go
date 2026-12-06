package repl

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func viewApp(t *testing.T) (*App, *strings.Builder, string) {
	t.Helper()
	a, _, _ := newApp(t, &fakeChat{replies: []string{"ok"}}, "ai/smollm2")
	var out strings.Builder
	a.Term.Out, a.Term.Rich = &out, true
	a.Cwd = t.TempDir()
	return a, &out, a.Cwd
}

func TestViewRendersAMarkdownFile(t *testing.T) {
	a, out, dir := viewApp(t)
	os.WriteFile(filepath.Join(dir, "notes.md"), []byte("# Plan\n\nSome **bold** idea with \\(a \\times b\\).\n\n| Step | Who |\n|---|---|\n| one | me |\n"), 0o644)
	require(t, cmdView(context.Background(), a, "notes.md") == nil)
	s := stripANSI(out.String())
	for _, want := range []string{"notes.md", "Plan", "bold", "a × b", "Step", "one"} {
		require(t, strings.Contains(s, want), "missing", want, "\n", s)
	}
	require(t, !strings.Contains(s, "**") && !strings.Contains(s, `\times`), "raw markdown:\n", s)
}

func TestViewShowsCodeAsCode(t *testing.T) {
	a, out, dir := viewApp(t)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)
	require(t, cmdView(context.Background(), a, "main.go") == nil)
	s := stripANSI(out.String())
	require(t, strings.Contains(s, "func main() {}") && !strings.Contains(s, "```"), s)
}

func TestViewRefusesWhatItCantShow(t *testing.T) {
	a, _, dir := viewApp(t)
	os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0x7f, 'E', 'L', 'F', 0, 1, 2}, 0o644)
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	for args, want := range map[string]string{"": "usage", "nope.md": "no such file", "sub": "folder", "blob.bin": "not a text file"} {
		err := cmdView(context.Background(), a, args)
		require(t, err != nil && strings.Contains(err.Error(), want), args, err)
	}
}

type docPickers struct {
	*fakePickers
	title, doc string
}

func (d *docPickers) ViewDocument(title, doc string) error { d.title, d.doc = title, doc; return nil }

func TestViewGoesToAViewerPane(t *testing.T) {
	a, out, dir := viewApp(t)
	d := &docPickers{fakePickers: &fakePickers{}}
	a.Pickers = d
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("# Hi\n"), 0o644)
	require(t, cmdView(context.Background(), a, "a.md") == nil)
	require(t, d.title == "a.md" && d.doc == "# Hi\n", d.title, d.doc)
	require(t, out.Len() == 0, "printed inline too:", out.String())
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestViewRefusesDevicesAndPipes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /dev/zero on Windows")
	}
	a, _, _ := viewApp(t)
	err := cmdView(context.Background(), a, "/dev/zero")
	require(t, err != nil && strings.Contains(err.Error(), "not a regular file"), err)
}
