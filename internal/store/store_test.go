package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func require(t *testing.T, ok bool, msg ...any) {
	t.Helper()
	if !ok {
		t.Fatal(msg...)
	}
}

func open(t *testing.T) (*Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sub", "burrow.db")
	s, err := Open(p)
	require(t, err == nil, err)
	t.Cleanup(func() { s.Close() })
	return s, p
}

func TestMigrateIdempotent(t *testing.T) {
	s, p := open(t)
	s.Close()
	s2, err := Open(p)
	require(t, err == nil, err)
	defer s2.Close()
	var v int
	require(t, s2.db.QueryRow("PRAGMA user_version").Scan(&v) == nil && v == len(migrations), v)
}

func TestRoundTrip(t *testing.T) {
	s, _ := open(t)
	id, err := s.NewSession("ai/smollm2")
	require(t, err == nil && len(id) == 8, id, err)
	require(t, s.AddMessage(id, StoredMessage{Role: "user", Content: "hi", Model: "ai/smollm2", Effort: "med"}) == nil)
	require(t, s.AddMessage(id, StoredMessage{Role: "assistant", Content: "Hel", Reasoning: "r", Model: "ai/smollm2", Effort: "med", TokensIn: 3, TokensOut: 1, Interrupted: true}) == nil)
	ms, err := s.Messages(id)
	require(t, err == nil && len(ms) == 2, ms, err)
	require(t, ms[0].Role == "user" && ms[1].Interrupted && ms[1].Reasoning == "r" && ms[1].TokensIn == 3, ms)
	require(t, !ms[1].Created.IsZero(), ms[1].Created)
}

func TestTitleFromFirstUserMessage(t *testing.T) {
	s, _ := open(t)
	id, _ := s.NewSession("m")
	s.AddMessage(id, StoredMessage{Role: "user", Content: strings.Repeat("é", 100)})
	s.AddMessage(id, StoredMessage{Role: "user", Content: "second"})
	ss, err := s.Sessions(10)
	require(t, err == nil && len(ss) == 1, ss, err)
	require(t, utf8.RuneCountInString(ss[0].Title) == 60 && ss[0].Count == 2, ss[0])
}

func TestTitleSingleLine(t *testing.T) {
	s, _ := open(t)
	id, _ := s.NewSession("m")
	s.AddMessage(id, StoredMessage{Role: "user", Content: "line one\nline two"})
	ss, _ := s.Sessions(1)
	require(t, ss[0].Title == "line one line two", ss[0].Title)
}

func TestSessionsNewestFirst(t *testing.T) {
	s, _ := open(t)
	a, _ := s.NewSession("m")
	time.Sleep(5 * time.Millisecond)
	b, _ := s.NewSession("m")
	ss, _ := s.Sessions(10)
	require(t, len(ss) == 2 && ss[0].ID == b && ss[1].ID == a, ss)
	got, err := s.Session(a)
	require(t, err == nil && got.ID == a, got, err)
}

func TestDBFilePerms(t *testing.T) {
	_, p := open(t)
	fi, err := os.Stat(filepath.Dir(p))
	require(t, err == nil && (runtime.GOOS == "windows" || fi.Mode().Perm() == 0o700), fi.Mode())
}

func TestMigrationKeepsOldData(t *testing.T) {
	p := filepath.Join(t.TempDir(), "burrow.db")
	all := migrations
	migrations = all[:1]
	old, err := Open(p)
	require(t, err == nil, err)
	id, _ := old.NewSession("m")
	require(t, old.AddMessage(id, StoredMessage{Role: "user", Content: "kept", Model: "m"}) == nil)
	old.Close()
	migrations = all
	s, err := Open(p)
	require(t, err == nil, err)
	defer s.Close()
	var v int
	require(t, s.db.QueryRow("PRAGMA user_version").Scan(&v) == nil && v == len(migrations), v)
	ms, err := s.Messages(id)
	require(t, err == nil && len(ms) == 1 && ms[0].Content == "kept", ms, err)
}
