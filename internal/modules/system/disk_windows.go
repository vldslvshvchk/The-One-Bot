//go:build windows

package system

func diskUsage(_ string) (usedBytes, totalBytes uint64, ok bool) {
	return 0, 0, false
}
