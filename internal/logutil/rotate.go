package logutil

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// DefaultMaxBytes is the default log rotation threshold (2 MiB).
const DefaultMaxBytes int64 = 2 << 20

// RotateIfNeeded performs copytruncate rotation when path exceeds maxBytes.
// Truncating in-place keeps file descriptors opened with `>>` (e.g. by init scripts)
// writing to the active log file without requiring a process restart.
func RotateIfNeeded(path string, maxBytes int64) (rotated bool, err error) {
	if path == "" || maxBytes <= 0 {
		return false, nil
	}
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if st.Size() <= maxBytes {
		return false, nil
	}

	if err := copyFile(path, path+".old"); err != nil {
		return false, fmt.Errorf("copy log backup: %w", err)
	}
	if err := os.Truncate(path, 0); err != nil {
		return false, fmt.Errorf("truncate log: %w", err)
	}
	return true, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// TailLines returns up to the last n non-empty-trailing lines from path,
// capped to maxBytes read from the end and maxRunes returned.
func TailLines(path string, n int, maxRunes int) (string, error) {
	if n <= 0 {
		n = 30
	}
	if maxRunes <= 0 {
		maxRunes = 3500
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	const readCap int64 = 64 << 10
	start := int64(0)
	if st.Size() > readCap {
		start = st.Size() - readCap
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, readCap))
	if err != nil {
		return "", err
	}

	text := strings.TrimRight(string(raw), "\r\n")
	if text == "" {
		return "", nil
	}
	lines := strings.Split(text, "\n")
	if start > 0 && len(lines) > 1 {
		// Drop likely partial first line when seeking mid-file.
		lines = lines[1:]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	res := strings.Join(lines, "\n")
	r := []rune(res)
	if len(r) > maxRunes {
		res = "…" + string(r[len(r)-maxRunes+1:])
	}
	return res, nil
}
