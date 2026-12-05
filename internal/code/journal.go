package code

import "burrow/internal/store"

// Journal records /code steps (for /undo) and check approvals. It is the
// store: the on-disk one, or an in-memory one for an incognito chat.
type Journal interface {
	SaveStep(st store.CodeStep) (int64, error)
	LastApplied(dir string) (store.CodeStep, bool, error)
	MarkUndone(id int64) error
	CheckApproval(dir, argv string) (approved, known bool, err error)
	SetCheckApproval(dir, argv string, approved bool) error
}
