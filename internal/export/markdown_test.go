package export

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"burrow/internal/store"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

var day = time.Date(2026, 11, 28, 14, 3, 0, 0, time.UTC)

func sample() (store.Session, []store.StoredMessage) {
	s := store.Session{ID: "ab12cd34", Title: "find big files", Model: "ai/qwen3:4b", Created: day}
	ms := []store.StoredMessage{
		{Role: "user", Content: "find big files", Model: "ai/qwen3:4b", Effort: "med", Created: day},
		{Role: "assistant", Content: "Use du:\n\n```sh\ndu -ah . | sort -rh | head\n```", Reasoning: "think", Model: "ai/qwen3:4b", Effort: "med", TokensIn: 10, TokensOut: 20, Created: day},
	}
	return s, ms
}

func TestRenderFrontMatterAndSections(t *testing.T) {
	s, ms := sample()
	ms[1].Reasoning = ""
	got := string(Render(s, ms))
	want := `---
title: "find big files"
date: 2026-11-28T14:03:00Z
model: ai/qwen3:4b
effort: med
session_id: ab12cd34
tokens_in: 10
tokens_out: 20
tool: burrow
---

# find big files

## You

find big files

## qwen3:4b

Use du:

` + "```sh\ndu -ah . | sort -rh | head\n```" + "\n"
	require(t, got == want, "\n"+got)
}

func TestRenderThinkingDetails(t *testing.T) {
	s, ms := sample()
	got := string(Render(s, ms))
	require(t, strings.Contains(got, "<details><summary>Thinking</summary>\n\nthink\n\n</details>\n\nUse du:"), got)
}

func TestRenderInterrupted(t *testing.T) {
	s, ms := sample()
	ms[1].Interrupted = true
	require(t, strings.Contains(string(Render(s, ms)), "head\n```\n\n*(interrupted)*\n"))
}

func TestRenderLastOnlyLastAnswer(t *testing.T) {
	s, ms := sample()
	got := string(RenderLast(s, ms))
	require(t, !strings.Contains(got, "## You") && strings.Contains(got, "## qwen3:4b") && strings.Contains(got, "tool: burrow"), got)
}

func TestFrontMatterTitleEscaped(t *testing.T) {
	s, ms := sample()
	s.Title = `a: "b"`
	require(t, strings.Contains(string(Render(s, ms)), `title: "a: \"b\""`))
}

func TestSlug(t *testing.T) {
	require(t, Slug("How do I find big files?") == "how-do-i-find-big-files", Slug("How do I find big files?"))
	require(t, Slug("日本") == "chat")
	require(t, len(Slug(strings.Repeat("abc ", 40))) <= 50)
	require(t, !strings.HasSuffix(Slug(strings.Repeat("ab ", 40)), "-"))
}

func TestWriteNoOverwrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "exports")
	p1, err := Write(dir, []byte("one"), day, "Hello", "")
	require(t, err == nil && filepath.Base(p1) == "2026-11-28-hello.md", p1, err)
	p2, _ := Write(dir, []byte("two"), day, "Hello", "")
	require(t, filepath.Base(p2) == "2026-11-28-hello-2.md", p2)
	b, _ := os.ReadFile(p1)
	require(t, string(b) == "one")
	fi, _ := os.Stat(p1)
	require(t, runtime.GOOS == "windows" || fi.Mode().Perm() == 0o600, fi.Mode())
}

func TestWriteExplicitPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.md")
	got, err := Write("/nonexistent", []byte("x"), day, "t", p)
	require(t, err == nil && got == p, got, err)
}

func TestExportExpandsTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	wd := t.TempDir()
	t.Chdir(wd)
	p, err := Write(filepath.Join(wd, "exports"), []byte("hi"), time.Now(), "t", "~/x.md")
	if err != nil || p != filepath.Join(home, "x.md") {
		t.Fatal(p, err)
	}
	if _, err := os.Stat(filepath.Join(home, "x.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wd, "~")); err == nil {
		t.Fatal("created a directory named ~")
	}
}
