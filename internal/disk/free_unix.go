//go:build !windows

package arr

import "golang.org/x/sys/unix"

// freeSpace returns the bytes free for us on the disk that holds dir.
func freeSpace(dir string) (int64, bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}
