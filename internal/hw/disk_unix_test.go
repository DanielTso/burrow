//go:build linux || darwin

package hw

import (
	"path/filepath"
	"testing"
)

func TestFreeDisk(t *testing.T) {
	n, ok := FreeDisk(t.TempDir())
	require(t, ok && n > 0, n, ok)
	_, ok = FreeDisk(filepath.Join(t.TempDir(), "missing"))
	require(t, !ok, "a missing path has no free space to report")
}
