package code

import (
	"errors"
	"fmt"
)

// ErrNothingToUndo means the directory has no applied step left to undo.
var ErrNothingToUndo = errors.New("nothing to undo here")

// Undo puts back the files of the last applied /code step in ws's directory
// and returns their paths. If any changed since /code wrote them, confirm is
// asked first; a no returns nil, nil.
func Undo(ws *Workspace, j Journal, confirm func(changed []string) (bool, error)) ([]string, error) {
	st, found, err := j.LastApplied(ws.Dir())
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNothingToUndo
	}
	var paths, changed []string
	files := make([]File, len(st.Files))
	for i, f := range st.Files {
		paths, files[i] = append(paths, f.Path), File{Path: f.Path, Content: f.Before}
		if c, err := ws.Read(f.Path); err != nil || SHA(c) != f.AfterSHA {
			changed = append(changed, f.Path)
		}
	}
	if len(changed) > 0 {
		if ok, err := confirm(changed); err != nil || !ok {
			return nil, err
		}
	}
	if err := ws.WriteAll(files); err != nil {
		return nil, fmt.Errorf("couldn't restore %w", err)
	}
	if err := j.MarkUndone(st.ID); err != nil {
		return nil, err
	}
	return paths, nil
}
