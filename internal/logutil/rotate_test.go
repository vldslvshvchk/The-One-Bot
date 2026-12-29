package logutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateIfNeededAndTailLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bot.log")

	content := strings.Repeat("line of log output\n", 100)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	rotated, err := RotateIfNeeded(path, 500)
	if err != nil || !rotated {
		t.Fatalf("expected rotation, got rotated=%v err=%v", rotated, err)
	}

	st, err := os.Stat(path)
	if err != nil || st.Size() != 0 {
		t.Fatalf("expected truncated active log, size=%d err=%v", st.Size(), err)
	}
	oldData, err := os.ReadFile(path + ".old")
	if err != nil || string(oldData) != content {
		t.Fatalf("backup mismatch: err=%v len=%d", err, len(oldData))
	}

	if err := os.WriteFile(path, []byte("a\nb\nc\nd\ne\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tail, err := TailLines(path, 3, 100)
	if err != nil || tail != "c\nd\ne" {
		t.Fatalf("TailLines = %q err=%v, want %q", tail, err, "c\nd\ne")
	}
}
