//go:build linux || darwin

package hw

import "syscall"

// FreeDisk is the free bytes, usable by an ordinary user, on the filesystem holding path.
func FreeDisk(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}
