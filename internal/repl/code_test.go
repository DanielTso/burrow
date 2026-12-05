package repl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"burrow/internal/config"
)

const xgo = "package x\n\nfunc X() int {\n\treturn 1\n}\n"

func codeReply(path, search, replace string) string {
	return path + "\n<<<<<<< SEARCH\n" + search + "=======\n" + replace + ">>>>>>> REPLACE\n"
}

// codeApp is an app whose working directory is a temp project holding files.
func codeApp(t *testing.T, files map[string]string, cfg func(*config.Config), replies ...string) (*App, string) {
	t.Helper()
	a, _ := newAppWith(t, &fakeChat{replies: replies}, "ai/smollm2", &fakeRunner{}, cfg)
	dir := t.TempDir()
	for p, c := range files {
		require(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755) == nil)
		require(t, os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644) == nil)
	}
	a.Cwd = dir
	a.Pickers.(*fakePickers).confirm = true
	return a, dir
}

func run(t *testing.T, a *App, line string) (string, error) {
	t.Helper()
	buf := a.Term.Out.(interface{ String() string })
	before := len(buf.String())
	_, _, err := Dispatch(context.Background(), a, line)
	return buf.String()[before:], err
}

func readF(t *testing.T, dir, p string) string {
	b, err := os.ReadFile(filepath.Join(dir, p))
	require(t, err == nil, err)
	return string(b)
}

func TestParseCodeArgs(t *testing.T) {
	task, paths := parseCodeArgs("fix @a.go the  thing @b.go")
	require(t, task == "fix the thing" && slices.Equal(paths, []string{"a.go", "b.go"}), task, paths)
}

func TestCodeUsage(t *testing.T) {
	a, _ := codeApp(t, map[string]string{"x.go": xgo}, nil, "unused")
	_, err := run(t, a, "/code @x.go")
	require(t, err != nil && strings.Contains(err.Error(), "usage: /code"), err)
	_, err = run(t, a, "/code fix @a @b @c @d")
	require(t, err != nil && strings.Contains(err.Error(), "up to 3 files"), err)
	require(t, a.Chat.(*fakeChat).calls == 0)
}

func TestCodeRefusesInDocker(t *testing.T) {
	a, _ := codeApp(t, map[string]string{"x.go": xgo}, nil, "unused")
	a.Getenv = func(k string) string {
		if k == "BURROW_DOCKER" {
			return "1"
		}
		return ""
	}
	_, err := run(t, a, "/code fix @x.go")
	require(t, err != nil && strings.Contains(err.Error(), "/code needs the installed burrow binary; it isn't available in the Docker image"), err)
	require(t, a.Chat.(*fakeChat).calls == 0)
}

func TestCodeAppliesAndUndo(t *testing.T) {
	a, dir := codeApp(t, map[string]string{"x.go": xgo}, nil, codeReply("x.go", "\treturn 1\n", "\treturn 2\n"))
	out, err := run(t, a, "/code make it return 2 @x.go")
	require(t, err == nil && strings.Contains(out, "✓ applied") && strings.Contains(readF(t, dir, "x.go"), "return 2"), out, err)
	require(t, strings.Contains(out, "-\treturn 1") && strings.Contains(out, "+\treturn 2"), out)
	out, err = run(t, a, "/undo")
	require(t, err == nil && strings.Contains(out, "restored x.go") && readF(t, dir, "x.go") == xgo, out, err)
	out, err = run(t, a, "/undo")
	require(t, err == nil && strings.Contains(out, "nothing to undo here"), out, err)
}

func TestCodeIncognitoUsesMemory(t *testing.T) {
	a, dir := codeApp(t, map[string]string{"x.go": xgo}, nil, codeReply("x.go", "\treturn 1\n", "\treturn 2\n"))
	require(t, a.StartSession(context.Background(), a.Sess.Model, true) == nil)
	_, err := run(t, a, "/code make it return 2 @x.go")
	require(t, err == nil && readF(t, dir, "x.go") != xgo, err)
	_, found, err := a.Store.LastApplied(dir)
	require(t, err == nil && !found, "incognito must not write code steps to the store")
	out, err := run(t, a, "/undo")
	require(t, err == nil && strings.Contains(out, "restored x.go") && readF(t, dir, "x.go") == xgo, out, err)
}

func TestUndoAsksWhenFileChanged(t *testing.T) {
	a, dir := codeApp(t, map[string]string{"x.go": xgo}, nil, codeReply("x.go", "\treturn 1\n", "\treturn 2\n"))
	_, err := run(t, a, "/code make it return 2 @x.go")
	require(t, err == nil, err)
	require(t, os.WriteFile(filepath.Join(dir, "x.go"), []byte("mine\n"), 0o644) == nil)
	p := a.Pickers.(*fakePickers)
	p.confirm, p.asked = false, nil
	_, err = run(t, a, "/undo")
	require(t, err == nil && readF(t, dir, "x.go") == "mine\n", err)
	require(t, len(p.asked) == 1 && strings.Contains(p.asked[0], "x.go changed since /code wrote it; undo anyway?"), p.asked)
	_, found, _ := a.Store.LastApplied(dir)
	require(t, found, "a declined undo must not mark the step undone")
	p.confirm = true
	_, err = run(t, a, "/undo")
	require(t, err == nil && readF(t, dir, "x.go") == xgo, err)
}

func TestUndoRestoresAllFilesOfStep(t *testing.T) {
	files := map[string]string{"a.go": "package a\nvar A = 1\n", "b.go": "package b\nvar B = 1\n"}
	a, dir := codeApp(t, files, nil,
		codeReply("a.go", "var A = 1\n", "var A = 2\n")+codeReply("b.go", "var B = 1\n", "var B = 2\n"))
	_, err := run(t, a, "/code bump both @a.go @b.go")
	require(t, err == nil && readF(t, dir, "a.go") != files["a.go"] && readF(t, dir, "b.go") != files["b.go"], err)
	out, err := run(t, a, "/undo")
	require(t, err == nil && strings.Contains(out, "restored a.go, b.go"), out, err)
	require(t, readF(t, dir, "a.go") == files["a.go"] && readF(t, dir, "b.go") == files["b.go"])
}

func TestCheckApprovalAskedOnce(t *testing.T) {
	if _, err := exec.LookPath("true"); err != nil {
		t.Skip("true isn't on PATH")
	}
	a, _ := codeApp(t, map[string]string{"go.mod": "module x\n", "x.go": xgo},
		func(c *config.Config) { c.Code.Check = "true" },
		codeReply("x.go", "\treturn 1\n", "\treturn 2\n"), codeReply("x.go", "\treturn 2\n", "\treturn 3\n"))
	p := a.Pickers.(*fakePickers)
	out, err := run(t, a, "/code two @x.go")
	require(t, err == nil && strings.Contains(out, "true ok"), out, err)
	asks := func() int {
		n := 0
		for _, q := range p.asked {
			if strings.Contains(q, "after each /code edit") {
				n++
			}
		}
		return n
	}
	require(t, asks() == 1, p.asked)
	_, err = run(t, a, "/code three @x.go")
	require(t, err == nil && asks() == 1, p.asked, err)
}

func TestCompleterAtPaths(t *testing.T) {
	a, dir := codeApp(t, map[string]string{"main.go": "package main\n", "cmd/x/y.go": "package x\n", ".hidden": ""}, nil, "unused")
	require(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755) == nil)
	c := completer{a}
	got := func(line string) []string {
		out, _ := c.Do([]rune(line), len([]rune(line)))
		var s []string
		for _, r := range out {
			s = append(s, string(r))
		}
		return s
	}
	require(t, slices.Equal(got("/code fix @ma"), []string{"in.go"}), got("/code fix @ma"))
	require(t, slices.Equal(got("/code fix @cm"), []string{"d/"}), got("/code fix @cm"))
	require(t, slices.Equal(got("/code fix @cmd/x/"), []string{"y.go"}), got("/code fix @cmd/x/"))
	require(t, !slices.Contains(got("/code fix @"), ".git/") && !slices.Contains(got("/code fix @"), ".hidden"), got("/code fix @"))
}

func TestCodeWithoutFilePicksSuggestion(t *testing.T) {
	files := map[string]string{"x.go": xgo, "cart/total.go": "package cart\n\n// Total adds up the prices.\nfunc Total(prices []int) int {\n\tsum := 0\n\tfor i := 1; i < len(prices); i++ {\n\t\tsum += prices[i]\n\t}\n\treturn sum\n}\n"}
	a, dir := codeApp(t, files, nil, codeReply("cart/total.go", "\tfor i := 1; i < len(prices); i++ {\n", "\tfor i := 0; i < len(prices); i++ {\n"))
	p := a.Pickers.(*fakePickers)
	p.index = []int{0}
	out, err := run(t, a, "/code Total skips the first of the prices")
	require(t, err == nil && strings.Contains(out, "✓ applied"), out, err)
	require(t, len(p.asked) > 0 && p.asked[0] == "Which file should /code edit?", p.asked)
	require(t, strings.Contains(readF(t, dir, "cart/total.go"), "i := 0"), readF(t, dir, "cart/total.go"))
}

func TestCodeWithoutFileNoMatch(t *testing.T) {
	a, _ := codeApp(t, map[string]string{"x.go": xgo}, nil, "unused")
	_, err := run(t, a, "/code the zebra stripes are wrong")
	require(t, err != nil && strings.Contains(err.Error(), "name it with @file"), err)
	require(t, a.Chat.(*fakeChat).calls == 0)
}
