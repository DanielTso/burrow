// Package memory keeps what burrow knows about the user in one plain
// Markdown file (USER.md) that the user can read and edit by hand.
package memory

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type Memory struct {
	Path      string
	MaxTokens int
}

const header = "# About me\n\n"

// Load returns the file's text. overCap means it's bigger than MaxTokens
// (chars/4) and should be trimmed by the user.
func (m Memory) Load() (string, bool, error) {
	b, err := os.ReadFile(m.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	s := string(b)
	return s, m.MaxTokens > 0 && len(s)/4 > m.MaxTokens, nil
}

// Facts returns the "- " bullet lines, without the bullet.
func (m Memory) Facts() ([]string, error) {
	s, _, err := m.Load()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if f, ok := strings.CutPrefix(l, "- "); ok {
			out = append(out, strings.TrimSpace(f))
		}
	}
	return out, nil
}

// Append adds one fact as a bullet, skipping exact duplicates (ignoring case).
func (m Memory) Append(fact string) error {
	fact = strings.Join(strings.Fields(fact), " ")
	if fact == "" {
		return errors.New("nothing to remember")
	}
	existing, err := m.Facts()
	if err != nil {
		return err
	}
	for _, e := range existing {
		if strings.EqualFold(e, fact) {
			return nil
		}
	}
	s, _, err := m.Load()
	if err != nil {
		return err
	}
	if s == "" {
		s = header
	} else if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return m.write(s + "- " + fact + "\n")
}

// Remove deletes the index-th fact (0-based, as returned by Facts),
// leaving every other line exactly as it was.
func (m Memory) Remove(index int) error {
	s, _, err := m.Load()
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(s, "\n")
	n := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "- ") {
			n++
			if n == index {
				return m.write(strings.Join(append(lines[:i:i], lines[i+1:]...), ""))
			}
		}
	}
	return fmt.Errorf("no memory #%d", index+1)
}

func (m Memory) write(s string) error {
	if err := os.MkdirAll(filepath.Dir(m.Path), 0o700); err != nil {
		return err
	}
	tmp := m.Path + ".tmp"
	if err := os.WriteFile(tmp, []byte(s), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.Path)
}
