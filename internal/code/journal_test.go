package code

import (
	"path/filepath"
	"testing"

	"burrow/internal/store"
)

func journals(t *testing.T) map[string]Journal {
	st, err := store.Open(filepath.Join(t.TempDir(), "burrow.db"))
	require(t, err == nil, err)
	t.Cleanup(func() { st.Close() })
	return map[string]Journal{"store": st, "memory": NewMemJournal()}
}

func TestJournalStack(t *testing.T) {
	for name, j := range journals(t) {
		t.Run(name, func(t *testing.T) {
			save := func(dir, task string, applied bool) int64 {
				id, err := j.SaveStep(store.CodeStep{Dir: dir, Task: task, Applied: applied,
					Files: []store.FileChange{{Path: "f.go", Before: task, AfterSHA: SHA("after " + task)}}})
				require(t, err == nil && id > 0, id, err)
				return id
			}
			a := save("/p", "A", true)
			b := save("/p", "B", true)
			save("/q", "C", true)
			save("/p", "D", false)
			last := func(dir string) (store.CodeStep, bool) {
				s, ok, err := j.LastApplied(dir)
				require(t, err == nil, err)
				return s, ok
			}
			s, ok := last("/p")
			require(t, ok && s.ID == b && s.Task == "B" && len(s.Files) == 1 && s.Files[0].Before == "B", s)
			require(t, j.MarkUndone(b) == nil)
			s, ok = last("/p")
			require(t, ok && s.ID == a, s)
			require(t, j.MarkUndone(a) == nil)
			_, ok = last("/p")
			require(t, !ok)
			s, ok = last("/q")
			require(t, ok && s.Task == "C", s)
		})
	}
}

func TestStepFilesRoundTrip(t *testing.T) {
	for name, j := range journals(t) {
		t.Run(name, func(t *testing.T) {
			ok := true
			files := []store.FileChange{{Path: "b.go", Before: "x\r\ny\r\n", AfterSHA: "1"}, {Path: "a.go", Before: "héllo — 世界\n", AfterSHA: "2"}}
			_, err := j.SaveStep(store.CodeStep{Dir: "/p", Task: "t", Model: "m", Edits: "e", Applied: true, CheckOK: &ok,
				CheckOutput: "fine", PromptTokens: 10, CachedTokens: 4, CompletionTokens: 3, Millis: 1500, Files: files})
			require(t, err == nil, err)
			s, found, err := j.LastApplied("/p")
			require(t, err == nil && found, err)
			require(t, len(s.Files) == 2 && s.Files[0] == files[0] && s.Files[1] == files[1], s.Files)
			require(t, s.CheckOK != nil && *s.CheckOK && s.PromptTokens == 10 && s.CachedTokens == 4 && s.Millis == 1500 && s.Edits == "e", s)
		})
	}
}

func TestCheckApproval(t *testing.T) {
	for name, j := range journals(t) {
		t.Run(name, func(t *testing.T) {
			_, known, err := j.CheckApproval("/p", "go build ./...")
			require(t, err == nil && !known, known, err)
			require(t, j.SetCheckApproval("/p", "go build ./...", true) == nil)
			ok, known, err := j.CheckApproval("/p", "go build ./...")
			require(t, err == nil && ok && known, ok, known, err)
			_, known, _ = j.CheckApproval("/p", "make test")
			require(t, !known)
			require(t, j.SetCheckApproval("/p", "go build ./...", false) == nil)
			ok, known, _ = j.CheckApproval("/p", "go build ./...")
			require(t, !ok && known)
		})
	}
}
