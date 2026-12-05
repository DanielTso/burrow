//go:build darwin

package hw

import (
	"errors"

	"golang.org/x/sys/unix"
)

// Detect reads this machine's memory. The error says why it can't tell.
func Detect() (Memory, error) {
	ram, err := unix.SysctlUint64("hw.memsize")
	if err != nil || ram == 0 {
		return Memory{}, errors.New("couldn't read this Mac's memory (sysctl hw.memsize)")
	}
	return unified(int64(ram)), nil
}

// Now is not read on macOS.
func Now() (Usage, bool) { return Usage{}, false }
