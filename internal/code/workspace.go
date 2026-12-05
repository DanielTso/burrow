// Package code is /code: a small edit to files the owner names, driven by Go.
package code

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// OffLimits is the directory /code never reads, writes or completes.
const OffLimits = ".git"

// Workspace is the only way /code reads or writes files. Everything goes
// through an os.Root, so nothing outside the working directory is reachable,
// symlinks included.
type Workspace struct {
	dir  string
	real string // dir with symlinks resolved
	root *os.Root
}

func resolve(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// OpenWorkspace confines /code to dir. It refuses the home directory and a
// filesystem root (/, or C:\ on Windows).
func OpenWorkspace(dir, home string) (*Workspace, error) {
	d := resolve(dir)
	if filepath.Dir(d) == d || (home != "" && d == resolve(home)) {
		return nil, fmt.Errorf("/code needs a project directory, not %s", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Workspace{dir: filepath.Clean(dir), real: d, root: root}, nil
}

func (w *Workspace) Close() error { return w.root.Close() }
func (w *Workspace) Dir() string  { return w.dir }

// Rel turns what the owner typed into a clean path relative to the
// workspace, and checks that it names a regular file inside it.
func (w *Workspace) Rel(p string) (string, error) {
	orig := strings.TrimSpace(p)
	p = trimPath(p)
	if p == "" {
		return "", fmt.Errorf("no such file: %s", orig)
	}
	if filepath.IsAbs(p) {
		r, ok := within(w.dir, p)
		if !ok {
			r, ok = within(w.real, p)
		}
		if !ok {
			return "", fmt.Errorf("%s is outside this directory", p)
		}
		p = r
	}
	p = path.Clean(filepath.ToSlash(p))
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", fmt.Errorf("%s is outside this directory", orig)
	}
	for _, part := range strings.Split(p, "/") {
		if part == OffLimits {
			return "", fmt.Errorf("/code doesn't touch .git: %s", p)
		}
	}
	st, err := w.root.Stat(p)
	if err != nil {
		if _, lerr := w.root.Lstat(p); lerr == nil {
			return "", fmt.Errorf("%s is outside this directory", p)
		}
		return "", fmt.Errorf("no such file: %s", p)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("no such file: %s (not a regular file)", p)
	}
	return p, nil
}

func within(dir, p string) (string, bool) {
	r, err := filepath.Rel(dir, filepath.Clean(p))
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return r, true
}

// Read returns the file's content.
func (w *Workspace) Read(rel string) (string, error) {
	b, err := w.root.ReadFile(rel)
	if err != nil {
		if _, lerr := w.root.Lstat(rel); lerr == nil {
			return "", fmt.Errorf("%s is outside this directory", rel)
		}
		return "", fmt.Errorf("no such file: %s", rel)
	}
	return string(b), nil
}

// WriteAtomic replaces rel with content: a temp file in the same directory,
// with the original mode, renamed over it.
func (w *Workspace) WriteAtomic(rel, content string) error {
	mode := os.FileMode(0o644)
	if st, err := w.root.Stat(rel); err == nil {
		mode = st.Mode().Perm()
	}
	var rnd [6]byte
	rand.Read(rnd[:])
	tmp := rel + ".burrow-tmp-" + hex.EncodeToString(rnd[:])
	f, err := w.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = w.root.Chmod(tmp, mode) // undo the umask
	}
	if err == nil {
		err = w.root.Rename(tmp, rel)
	}
	if err != nil {
		w.root.Remove(tmp)
	}
	return err
}

// WriteAll writes every file or none. If one can't be written, each file
// already replaced is put back as it was, or removed if it didn't exist. A
// file that exists but can't be read is not written, since it couldn't be
// put back. The error starts with the failing path.
func (w *Workspace) WriteAll(files []File) error {
	type prior struct {
		path, content string
		existed       bool
	}
	var done []prior
	for _, f := range files {
		old, err := w.root.ReadFile(f.Path)
		existed := err == nil
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			err = w.WriteAtomic(f.Path, f.Content)
		}
		if err != nil {
			for _, d := range done {
				if d.existed {
					w.WriteAtomic(d.path, d.content)
				} else {
					w.root.Remove(d.path)
				}
			}
			return fmt.Errorf("%s: %w", f.Path, err)
		}
		done = append(done, prior{f.Path, string(old), existed})
	}
	return nil
}

// SHA is the hex sha256 of s.
func SHA(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
