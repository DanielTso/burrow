//go:build !linux && !darwin

package hw

import (
	"fmt"
	"runtime"
)

// Detect can't tell on this OS.
func Detect() (Memory, error) {
	return Memory{}, fmt.Errorf("reading memory isn't supported on %s", runtime.GOOS)
}

// Now can't tell on this OS.
func Now() (Usage, bool) { return Usage{}, false }
