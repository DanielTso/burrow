package store

import (
	"os"
	"testing"
)

func TestStepStack(t *testing.T) {
	s, _ := open(t)
	save := func(dir, task string, applied bool) int64 {
		id, err := s.SaveStep(CodeStep{Dir: dir, Task: task, Applied: applied,
			Files: []FileChange{{Path: "f.go", Before: task, AfterSHA: "after " + task}}})
		require(t, err == nil && id > 0, id, err)
		return id
	}
	a := save("/p", "A", true)
	b := save("/p", "B", true)
	save("/q", "C", true)
	save("/p", "D", false)
	last := func(dir string) (CodeStep, bool) {
		st, ok, err := s.LastApplied(dir)
		require(t, err == nil, err)
		return st, ok
	}
	st, ok := last("/p")
	require(t, ok && st.ID == b && st.Task == "B" && len(st.Files) == 1 && st.Files[0].Before == "B", st)
	require(t, s.MarkUndone(b) == nil)
	st, ok = last("/p")
	require(t, ok && st.ID == a, st)
	require(t, s.MarkUndone(a) == nil)
	_, ok = last("/p")
	require(t, !ok)
	st, ok = last("/q")
	require(t, ok && st.Task == "C", st)
}

func TestStepFilesRoundTrip(t *testing.T) {
	s, _ := open(t)
	ok := true
	files := []FileChange{{Path: "b.go", Before: "x\r\ny\r\n", AfterSHA: "1"}, {Path: "a.go", Before: "héllo — 世界\n", AfterSHA: "2"}}
	_, err := s.SaveStep(CodeStep{Dir: "/p", Task: "t", Model: "m", Edits: "e", Applied: true, CheckOK: &ok,
		CheckOutput: "fine", PromptTokens: 10, CachedTokens: 4, CompletionTokens: 3, Millis: 1500, Files: files})
	require(t, err == nil, err)
	st, found, err := s.LastApplied("/p")
	require(t, err == nil && found, err)
	require(t, len(st.Files) == 2 && st.Files[0] == files[0] && st.Files[1] == files[1], st.Files)
	require(t, st.CheckOK != nil && *st.CheckOK && st.PromptTokens == 10 && st.CachedTokens == 4 && st.Millis == 1500 && st.Edits == "e", st)
}

func TestCheckApproval(t *testing.T) {
	s, _ := open(t)
	_, known, err := s.CheckApproval("/p", "go build ./...")
	require(t, err == nil && !known, known, err)
	require(t, s.SetCheckApproval("/p", "go build ./...", true) == nil)
	ok, known, err := s.CheckApproval("/p", "go build ./...")
	require(t, err == nil && ok && known, ok, known, err)
	_, known, _ = s.CheckApproval("/p", "make test")
	require(t, !known)
	require(t, s.SetCheckApproval("/p", "go build ./...", false) == nil)
	ok, known, _ = s.CheckApproval("/p", "go build ./...")
	require(t, !ok && known)
}

// Incognito chats keep /code's journal in an in-memory store.
func TestOpenInMemory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	s, err := Open(":memory:")
	require(t, err == nil, err)
	defer s.Close()
	id, err := s.SaveStep(CodeStep{Dir: "/p", Task: "t", Applied: true, Files: []FileChange{{Path: "f.go", Before: "x", AfterSHA: "h"}}})
	require(t, err == nil, err)
	st, ok, err := s.LastApplied("/p")
	require(t, err == nil && ok && st.ID == id && len(st.Files) == 1, st, ok, err)
	ents, _ := os.ReadDir(dir)
	require(t, len(ents) == 0, "nothing reaches the disk", ents)
}
