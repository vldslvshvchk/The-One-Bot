//go:build windows

package system

func diskUsage(_ string) (totalBytes, usedBytes, freeBytes uint64, ok bool) {
	return 0, 0, 0, false
}
