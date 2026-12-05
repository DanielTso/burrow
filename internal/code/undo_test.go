package code

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"burrow/internal/store"
)

func undoRig(t *testing.T, files map[string]string) (*Workspace, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		writeFile(t, filepath.Join(dir, p), c, 0o644)
	}
	st, err := store.Open(":memory:")
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	return openWS(t, dir), st, dir
}

func never(t *testing.T) func([]string) (bool, error) {
	return func(c []string) (bool, error) { t.Fatal("asked for", c); return false, nil }
}

func TestUndoNothing(t *testing.T) {
	ws, st, _ := undoRig(t, nil)
	_, err := Undo(ws, st, never(t))
	require(t, errors.Is(err, ErrNothingToUndo), err)
}

func TestUndoRestores(t *testing.T) {
	ws, st, dir := undoRig(t, map[string]string{"a.go": "new a\n", "b.go": "new b\n"})
	_, err := st.SaveStep(store.CodeStep{Dir: ws.Dir(), Task: "t", Applied: true, Files: []store.FileChange{
		{Path: "a.go", Before: "old a\n", AfterSHA: SHA("new a\n")}, {Path: "b.go", Before: "old b\n", AfterSHA: SHA("new b\n")}}})
	require(t, err == nil, err)
	got, err := Undo(ws, st, never(t))
	require(t, err == nil && len(got) == 2 && got[0] == "a.go" && got[1] == "b.go", got, err)
	a, _ := os.ReadFile(filepath.Join(dir, "a.go"))
	require(t, string(a) == "old a\n", string(a))
	_, err = Undo(ws, st, never(t))
	require(t, errors.Is(err, ErrNothingToUndo), "the step is marked undone", err)
}

func TestUndoDeclined(t *testing.T) {
	ws, st, dir := undoRig(t, map[string]string{"a.go": "edited by hand\n"})
	st.SaveStep(store.CodeStep{Dir: ws.Dir(), Task: "t", Applied: true, Files: []store.FileChange{
		{Path: "a.go", Before: "old\n", AfterSHA: SHA("new\n")}}})
	var asked []string
	got, err := Undo(ws, st, func(c []string) (bool, error) { asked = c; return false, nil })
	require(t, err == nil && got == nil && len(asked) == 1 && asked[0] == "a.go", got, err, asked)
	a, _ := os.ReadFile(filepath.Join(dir, "a.go"))
	require(t, string(a) == "edited by hand\n", string(a))
	_, found, _ := st.LastApplied(ws.Dir())
	require(t, found, "a declined undo leaves the step in place")
}

// A file deleted since /code wrote it is re-created by undo; if a later
// file then fails, it is removed again, not left empty.
func TestUndoFailureRemovesRecreatedFile(t *testing.T) {
	ws, st, dir := undoRig(t, nil)
	require(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755) == nil)
	st.SaveStep(store.CodeStep{Dir: ws.Dir(), Task: "t", Applied: true, Files: []store.FileChange{
		{Path: "gone.go", Before: "old\n", AfterSHA: SHA("new\n")}, {Path: "sub", Before: "x\n", AfterSHA: SHA("y\n")}}})
	_, err := Undo(ws, st, func([]string) (bool, error) { return true, nil })
	require(t, err != nil, err)
	_, err = os.Stat(filepath.Join(dir, "gone.go"))
	require(t, os.IsNotExist(err), err)
}
