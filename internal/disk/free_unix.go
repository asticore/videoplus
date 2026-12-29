//go:build !windows

// Package disk answers questions about the disks of this computer.
package disk

import "golang.org/x/sys/unix"

// Free returns the bytes free for us on the disk that holds dir.
func Free(dir string) (int64, bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

// Total returns the size of the disk that holds dir.
func Total(dir string) (int64, bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Blocks) * int64(st.Bsize), true
}
