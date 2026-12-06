// Package store keeps chat sessions and messages in one SQLite file.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

type Session struct {
	ID, Title, Model string
	Created, Updated time.Time
	Count            int
}

type StoredMessage struct {
	Role, Content, Reasoning, Model, Effort string
	TokensIn, TokensOut                     int
	Interrupted                             bool
	Created                                 time.Time
}

// migrations[i] moves the schema from user_version i to i+1. Append only.
var migrations = []string{
	`CREATE TABLE sessions (
		id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
	CREATE TABLE messages (
		id INTEGER PRIMARY KEY, session_id TEXT NOT NULL REFERENCES sessions(id),
		role TEXT NOT NULL, content TEXT NOT NULL, reasoning TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '', effort TEXT NOT NULL DEFAULT '',
		tokens_in INTEGER NOT NULL DEFAULT 0, tokens_out INTEGER NOT NULL DEFAULT 0,
		interrupted INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
	CREATE INDEX messages_session ON messages(session_id, id);`,
	`CREATE TABLE code_steps (
		id INTEGER PRIMARY KEY, dir TEXT NOT NULL, task TEXT NOT NULL, model TEXT NOT NULL DEFAULT '',
		edits TEXT NOT NULL DEFAULT '', applied INTEGER NOT NULL DEFAULT 0, check_ok INTEGER,
		check_output TEXT NOT NULL DEFAULT '', prompt_tokens INTEGER NOT NULL DEFAULT 0,
		cached_tokens INTEGER NOT NULL DEFAULT 0, completion_tokens INTEGER NOT NULL DEFAULT 0,
		millis INTEGER NOT NULL DEFAULT 0, undone INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
	CREATE INDEX code_steps_dir ON code_steps(dir, id);
	CREATE TABLE code_files (
		id INTEGER PRIMARY KEY, step_id INTEGER NOT NULL REFERENCES code_steps(id),
		path TEXT NOT NULL, before TEXT NOT NULL, after_sha TEXT NOT NULL);
	CREATE TABLE check_approvals (
		dir TEXT NOT NULL, argv TEXT NOT NULL, approved INTEGER NOT NULL, PRIMARY KEY(dir, argv));`,
	`CREATE VIRTUAL TABLE messages_fts USING fts5(content, content='messages', content_rowid='id', tokenize='porter unicode61');
	CREATE TRIGGER messages_fts_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(rowid, content) VALUES (new.id, new.content); END;
	CREATE TRIGGER messages_fts_ad AFTER DELETE ON messages BEGIN
		INSERT INTO messages_fts(messages_fts, rowid, content) VALUES ('delete', old.id, old.content); END;
	CREATE TRIGGER messages_fts_au AFTER UPDATE ON messages BEGIN
		INSERT INTO messages_fts(messages_fts, rowid, content) VALUES ('delete', old.id, old.content);
		INSERT INTO messages_fts(rowid, content) VALUES (new.id, new.content); END;
	INSERT INTO messages_fts(messages_fts) VALUES ('rebuild');`,
}

// Open creates the file (and a 0700 parent dir) if needed and migrates it.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(3000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store %s: %w", path, err)
	}
	os.Chmod(path, 0o600)
	return s, nil
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	for ; v < len(migrations); v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() int64 { return time.Now().UnixMilli() }

func (s *Store) NewSession(model string) (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	t := now()
	_, err := s.db.Exec(`INSERT INTO sessions(id, model, created_at, updated_at) VALUES(?,?,?,?)`, id, model, t, t)
	return id, err
}

func (s *Store) AddMessage(sessionID string, m StoredMessage) error {
	t := now()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO messages(session_id, role, content, reasoning, model, effort, tokens_in, tokens_out, interrupted, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, sessionID, m.Role, m.Content, m.Reasoning, m.Model, m.Effort, m.TokensIn, m.TokensOut, m.Interrupted, t); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET updated_at = ?, model = CASE WHEN ? != '' THEN ? ELSE model END WHERE id = ?`, t, m.Model, m.Model, sessionID); err != nil {
		return err
	}
	if m.Role == "user" {
		if _, err := tx.Exec(`UPDATE sessions SET title = ? WHERE id = ? AND title = ''`, title(m.Content), sessionID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func title(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 60 {
		r = r[:60]
	}
	return string(r)
}

func (s *Store) Messages(sessionID string) ([]StoredMessage, error) {
	rows, err := s.db.Query(`SELECT role, content, reasoning, model, effort, tokens_in, tokens_out, interrupted, created_at
		FROM messages WHERE session_id = ? ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredMessage
	for rows.Next() {
		var m StoredMessage
		var ts int64
		if err := rows.Scan(&m.Role, &m.Content, &m.Reasoning, &m.Model, &m.Effort, &m.TokensIn, &m.TokensOut, &m.Interrupted, &ts); err != nil {
			return nil, err
		}
		m.Created = time.UnixMilli(ts)
		out = append(out, m)
	}
	return out, rows.Err()
}

const sessionCols = `SELECT s.id, s.title, s.model, s.created_at, s.updated_at,
	(SELECT COUNT(*) FROM messages m WHERE m.session_id = s.id) FROM sessions s`

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var x Session
	var c, u int64
	err := sc.Scan(&x.ID, &x.Title, &x.Model, &c, &u, &x.Count)
	x.Created, x.Updated = time.UnixMilli(c), time.UnixMilli(u)
	return x, err
}

// Sessions lists sessions, most recently updated first.
func (s *Store) Sessions(limit int) ([]Session, error) {
	rows, err := s.db.Query(sessionCols+` ORDER BY s.updated_at DESC, s.rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Session returns one session by id.
func (s *Store) Session(id string) (Session, error) {
	x, err := scanSession(s.db.QueryRow(sessionCols+` WHERE s.id = ?`, id))
	if err == sql.ErrNoRows {
		return x, fmt.Errorf("no session %q", id)
	}
	return x, err
}
