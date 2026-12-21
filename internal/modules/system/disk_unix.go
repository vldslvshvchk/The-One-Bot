//go:build !windows

package system

import "syscall"

func diskUsage(path string) (usedBytes, totalBytes uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	if st.Blocks == 0 || int64(st.Bsize) <= 0 {
		return 0, 0, false
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	avail := st.Bavail * bsize
	if avail > total {
		return 0, total, true
	}
	return total - avail, total, true
}
