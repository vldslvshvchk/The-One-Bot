package sysutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAndCopyFileAtomic(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "state.json")

	if err := WriteFileAtomic(dst, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("unexpected content: %q err=%v", string(got), err)
	}

	copyDst := filepath.Join(dir, "copy.json")
	if err := CopyFileAtomic(dst, copyDst, 0o600); err != nil {
		t.Fatalf("CopyFileAtomic failed: %v", err)
	}
	got2, err := os.ReadFile(copyDst)
	if err != nil || string(got2) != `{"ok":true}` {
		t.Fatalf("unexpected copy content: %q err=%v", string(got2), err)
	}

	moveDst := filepath.Join(dir, "moved.json")
	if err := MoveOrCopyAtomic(copyDst, moveDst, 0o644); err != nil {
		t.Fatalf("MoveOrCopyAtomic failed: %v", err)
	}
	if _, err := os.Stat(moveDst); err != nil {
		t.Fatalf("expected moved file to exist: %v", err)
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := TruncateRunes("привет", 10); got != "привет" {
		t.Fatalf("unexpected short: %q", got)
	}
	if got := TruncateRunes("привет мир", 5); got != "прив…" {
		t.Fatalf("unexpected truncated: %q", got)
	}
}

func TestEnvWithoutLDLibraryPath(t *testing.T) {
	t.Setenv("LD_LIBRARY_PATH", "/opt/lib")
	for _, entry := range EnvWithoutLDLibraryPath() {
		if strings.HasPrefix(entry, "LD_LIBRARY_PATH=") {
			t.Fatalf("expected LD_LIBRARY_PATH to be stripped, found %q", entry)
		}
	}
}
