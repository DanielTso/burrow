package code

import (
	"slices"
	"sync"
	"time"

	"burrow/internal/store"
)

// Journal records /code steps (for /undo) and check approvals.
// *store.Store is one; NewMemJournal is the incognito one.
type Journal interface {
	SaveStep(st store.CodeStep) (int64, error)
	LastApplied(dir string) (store.CodeStep, bool, error)
	MarkUndone(id int64) error
	CheckApproval(dir, argv string) (approved, known bool, err error)
	SetCheckApproval(dir, argv string, approved bool) error
}

type memJournal struct {
	mu        sync.Mutex
	steps     []store.CodeStep
	approvals map[[2]string]bool
}

// NewMemJournal keeps everything in memory: nothing reaches the disk.
func NewMemJournal() Journal { return &memJournal{approvals: map[[2]string]bool{}} }

func (m *memJournal) SaveStep(st store.CodeStep) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st.ID, st.Created = int64(len(m.steps)+1), time.Now()
	st.Files = slices.Clone(st.Files)
	m.steps = append(m.steps, st)
	return st.ID, nil
}

func (m *memJournal) LastApplied(dir string) (store.CodeStep, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.steps) - 1; i >= 0; i-- {
		if s := m.steps[i]; s.Dir == dir && s.Applied && !s.Undone {
			s.Files = slices.Clone(s.Files)
			return s, true, nil
		}
	}
	return store.CodeStep{}, false, nil
}

func (m *memJournal) MarkUndone(id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id >= 1 && int(id) <= len(m.steps) {
		m.steps[id-1].Undone = true
	}
	return nil
}

func (m *memJournal) CheckApproval(dir, argv string) (bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.approvals[[2]string{dir, argv}]
	return a, ok, nil
}

func (m *memJournal) SetCheckApproval(dir, argv string, approved bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.approvals[[2]string{dir, argv}] = approved
	return nil
}
