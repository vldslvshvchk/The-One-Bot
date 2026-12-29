//go:build !windows

package system

import "syscall"

func diskUsage(path string) (totalBytes, usedBytes, freeBytes uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, 0, false
	}
	if st.Blocks == 0 || int64(st.Bsize) <= 0 {
		return 0, 0, 0, false
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	free := st.Bavail * bsize
	used := uint64(0)
	if st.Bfree <= st.Blocks {
		used = (st.Blocks - st.Bfree) * bsize
	}
	return total, used, free, true
}
