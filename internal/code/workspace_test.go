package code

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func require(t *testing.T, ok bool, args ...any) {
	t.Helper()
	if !ok {
		t.Fatal(args...)
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	require(t, os.MkdirAll(filepath.Dir(path), 0o755) == nil)
	require(t, os.WriteFile(path, []byte(content), mode) == nil)
}

func openWS(t *testing.T, dir string) *Workspace {
	t.Helper()
	w, err := OpenWorkspace(dir, "/nonexistent-home")
	require(t, err == nil, err)
	t.Cleanup(func() { w.Close() })
	return w
}

func TestOpenWorkspaceRefusesHomeAndRoot(t *testing.T) {
	home := t.TempDir()
	_, err := OpenWorkspace(home, home)
	require(t, err != nil && strings.Contains(err.Error(), "needs a project directory"), err)
	_, err = OpenWorkspace("/", home)
	require(t, err != nil && strings.Contains(err.Error(), "needs a project directory"), err)
}

func TestWorkspacePathForms(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a/x.go"), "package a\n", 0o644)
	writeFile(t, filepath.Join(dir, ".git/config"), "x", 0o644)
	w := openWS(t, dir)
	for _, p := range []string{"./a/x.go", "a/../a/x.go", filepath.Join(dir, "a/x.go"), "a/x.go,", " a/x.go. "} {
		rel, err := w.Rel(p)
		require(t, err == nil && rel == "a/x.go", p, rel, err)
	}
	for _, p := range []string{"../x.go", ".git/config", "a", "a/missing.go", "/etc/hostname"} {
		_, err := w.Rel(p)
		require(t, err != nil, "want error for", p)
	}
	_, err := w.Rel("a/missing.go")
	require(t, strings.Contains(err.Error(), "no such file: a/missing.go"), err)
}

func TestWorkspaceRefusesEscapingSymlink(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(other, "secret.go"), "secret", 0o644)
	require(t, os.Symlink(filepath.Join(other, "secret.go"), filepath.Join(dir, "link.go")) == nil)
	w := openWS(t, dir)
	_, err := w.Read("link.go")
	require(t, err != nil && strings.Contains(err.Error(), "outside this directory"), err)
}

func TestWriteAtomicKeepsMode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "run.sh"), "old\n", 0o755)
	w := openWS(t, dir)
	require(t, w.WriteAtomic("run.sh", "new\n") == nil)
	b, _ := os.ReadFile(filepath.Join(dir, "run.sh"))
	st, _ := os.Stat(filepath.Join(dir, "run.sh"))
	require(t, string(b) == "new\n" && st.Mode().Perm() == 0o755, string(b), st.Mode())
	left, _ := filepath.Glob(filepath.Join(dir, "*.burrow-tmp-*"))
	require(t, len(left) == 0, left)
	s, err := w.Read("run.sh")
	require(t, err == nil && s == "new\n", s, err)
}

func TestSHA(t *testing.T) {
	require(t, SHA("") == "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", SHA(""))
}
