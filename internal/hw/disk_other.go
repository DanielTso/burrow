//go:build !linux && !darwin

package hw

// FreeDisk can't tell on this OS.
func FreeDisk(string) (int64, bool) { return 0, false }
