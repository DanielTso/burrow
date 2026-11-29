package store

import (
	"database/sql"
	"time"
)

// FileChange is one file a /code step wrote: what it was before, and the
// hash of what burrow wrote (so /undo can tell if it changed since).
type FileChange struct{ Path, Before, AfterSHA string }

// CodeStep is one /code edit, applied or not.
type CodeStep struct {
	ID                                           int64
	Dir, Task, Model, Edits                      string
	Files                                        []FileChange
	Applied                                      bool
	CheckOK                                      *bool
	CheckOutput                                  string
	PromptTokens, CachedTokens, CompletionTokens int
	Millis                                       int64
	Undone                                       bool
	Created                                      time.Time
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SaveStep stores a step and its files together.
func (s *Store) SaveStep(st CodeStep) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var check any
	if st.CheckOK != nil {
		check = b2i(*st.CheckOK)
	}
	res, err := tx.Exec(`INSERT INTO code_steps (dir, task, model, edits, applied, check_ok, check_output,
		prompt_tokens, cached_tokens, completion_tokens, millis, undone, created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		st.Dir, st.Task, st.Model, st.Edits, b2i(st.Applied), check, st.CheckOutput,
		st.PromptTokens, st.CachedTokens, st.CompletionTokens, st.Millis, b2i(st.Undone), now())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, f := range st.Files {
		if _, err := tx.Exec(`INSERT INTO code_files (step_id, path, before, after_sha) VALUES (?,?,?,?)`,
			id, f.Path, f.Before, f.AfterSHA); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// LastApplied is the newest applied, not yet undone step in dir.
func (s *Store) LastApplied(dir string) (CodeStep, bool, error) {
	var st CodeStep
	var check sql.NullInt64
	var applied, undone int
	var created int64
	err := s.db.QueryRow(`SELECT id, dir, task, model, edits, applied, check_ok, check_output, prompt_tokens,
		cached_tokens, completion_tokens, millis, undone, created_at FROM code_steps
		WHERE dir = ? AND applied = 1 AND undone = 0 ORDER BY id DESC LIMIT 1`, dir).Scan(
		&st.ID, &st.Dir, &st.Task, &st.Model, &st.Edits, &applied, &check, &st.CheckOutput, &st.PromptTokens,
		&st.CachedTokens, &st.CompletionTokens, &st.Millis, &undone, &created)
	if err == sql.ErrNoRows {
		return CodeStep{}, false, nil
	}
	if err != nil {
		return CodeStep{}, false, err
	}
	st.Applied, st.Undone, st.Created = applied == 1, undone == 1, time.UnixMilli(created)
	if check.Valid {
		ok := check.Int64 == 1
		st.CheckOK = &ok
	}
	rows, err := s.db.Query(`SELECT path, before, after_sha FROM code_files WHERE step_id = ? ORDER BY id`, st.ID)
	if err != nil {
		return CodeStep{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var f FileChange
		if err := rows.Scan(&f.Path, &f.Before, &f.AfterSHA); err != nil {
			return CodeStep{}, false, err
		}
		st.Files = append(st.Files, f)
	}
	return st, true, rows.Err()
}

func (s *Store) MarkUndone(id int64) error {
	_, err := s.db.Exec(`UPDATE code_steps SET undone = 1 WHERE id = ?`, id)
	return err
}

// CheckApproval says whether the owner allowed argv to run after /code edits in dir.
func (s *Store) CheckApproval(dir, argv string) (approved, known bool, err error) {
	var a int
	err = s.db.QueryRow(`SELECT approved FROM check_approvals WHERE dir = ? AND argv = ?`, dir, argv).Scan(&a)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	return a == 1, err == nil, err
}

func (s *Store) SetCheckApproval(dir, argv string, approved bool) error {
	_, err := s.db.Exec(`INSERT INTO check_approvals (dir, argv, approved) VALUES (?,?,?)
		ON CONFLICT(dir, argv) DO UPDATE SET approved = excluded.approved`, dir, argv, b2i(approved))
	return err
}
