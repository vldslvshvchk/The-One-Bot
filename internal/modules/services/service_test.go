package services

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFindPIDsInDir(t *testing.T) {
	dir := t.TempDir()

	writeProc := func(pid, comm string) {
		p := filepath.Join(dir, pid)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "comm"), []byte(comm+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeProc("120", "hrneo")
	writeProc("45", "hrneo")
	writeProc("300", "hrweb")
	writeProc("self", "hrneo")

	got := findPIDsInDir(dir, "hrneo")
	want := []int{45, 120}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("findPIDsInDir() = %v, want %v", got, want)
	}
}

func TestParseVersionOutput(t *testing.T) {
	if got := parseVersionOutput("hrneo v3.24.0-1\nextra line"); got != "hrneo v3.24.0-1" {
		t.Fatalf("unexpected version: %q", got)
	}
	if got := parseVersionOutput("   \n"); got != "" {
		t.Fatalf("expected empty version, got %q", got)
	}
	// Rune-safe truncation on multibyte strings.
	longCyr := "версия-" + "абвгдеёжзийклмнопрстуфхцчшщъыьэюяабвгдеёжзийклмнопрс"
	got := parseVersionOutput(longCyr)
	if len([]rune(got)) != 48 {
		t.Fatalf("expected 48 runes, got %d (%q)", len([]rune(got)), got)
	}
}

func TestDefaultServicesHasHydraRoute(t *testing.T) {
	defs := DefaultServices()
	if len(defs) == 0 || defs[0].ID != "hydraroute" {
		t.Fatalf("expected hydraroute in default services, got %+v", defs)
	}
	if defs[0].InstallCmd == "" {
		t.Fatal("expected InstallCmd for hydraroute")
	}
}

func TestTailOutput(t *testing.T) {
	if got := tailOutput("short", 20); got != "short" {
		t.Fatalf("unexpected short tail: %q", got)
	}
	if got := tailOutput("abcdefghij", 5); got != "…ghij" {
		t.Fatalf("unexpected truncated tail: %q", got)
	}
}
