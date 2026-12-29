package sysutil

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// WriteFileAtomic writes data to a temporary file in the target directory,
// fsyncs it, sets mode, and atomically renames it over path.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// CopyFileAtomic streams src to a temporary file in dst's directory, fsyncs it,
// sets mode, and atomically renames it over dst without loading src into RAM.
func CopyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, filepath.Base(dst)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// MoveOrCopyAtomic replaces dst with src atomically. It fsyncs src and attempts
// a zero-copy rename first, falling back to CopyFileAtomic across filesystems.
func MoveOrCopyAtomic(src, dst string, mode os.FileMode) error {
	f, err := os.OpenFile(src, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	_ = f.Sync()
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(src, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", src, err)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	return CopyFileAtomic(src, dst, mode)
}

// EnvWithoutLDLibraryPath returns os.Environ() with LD_LIBRARY_PATH removed so
// Entware shared libraries do not interfere with firmware binaries or scripts.
func EnvWithoutLDLibraryPath() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "LD_LIBRARY_PATH=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// TruncateRunes truncates s to at most maxRunes Unicode code points,
// appending an ellipsis when truncated.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}
