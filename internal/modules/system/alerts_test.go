package system

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestParseMaxTempC(t *testing.T) {
	if v, ok := ParseMaxTempC("54°C"); !ok || v != 54 {
		t.Fatalf("got %v %v", v, ok)
	}
	if v, ok := ParseMaxTempC("2.4G 51°C • 5G 62°C"); !ok || v != 62 {
		t.Fatalf("got %v %v, want 62", v, ok)
	}
	if _, ok := ParseMaxTempC("N/A"); ok {
		t.Fatal("expected false for N/A")
	}
}

func TestEvalAlertsHysteresis(t *testing.T) {
	cfg := DefaultAlertConfig()
	active := make(map[string]bool)

	// Crossing high threshold triggers alert.
	evs := EvalAlerts(ResourceSnapshot{CPUTempC: 76, HasCPUTemp: true}, cfg, active)
	if len(evs) != 1 || evs[0].Recovery || evs[0].Key != "cpu_temp" {
		t.Fatalf("expected cpu_temp alert, got %+v", evs)
	}

	// Staying within hysteresis band (72°C) does not spam or recover.
	evs = EvalAlerts(ResourceSnapshot{CPUTempC: 72, HasCPUTemp: true}, cfg, active)
	if len(evs) != 0 {
		t.Fatalf("expected no duplicate alert, got %+v", evs)
	}

	// Dropping below clear threshold (69°C) triggers recovery.
	evs = EvalAlerts(ResourceSnapshot{CPUTempC: 69, HasCPUTemp: true}, cfg, active)
	if len(evs) != 1 || !evs[0].Recovery {
		t.Fatalf("expected recovery event, got %+v", evs)
	}

	// Low disk triggers alert.
	evs = EvalAlerts(ResourceSnapshot{DiskFreePct: 8, HasDisk: true, DiskPath: "/opt"}, cfg, active)
	if len(evs) != 1 || evs[0].Key != "disk_free" || evs[0].Recovery {
		t.Fatalf("expected disk_free alert, got %+v", evs)
	}
}

func TestBuildBackupArchive(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.env")
	dataDir := filepath.Join(dir, "data")
	_ = os.MkdirAll(dataDir, 0o700)
	_ = os.WriteFile(cfgPath, []byte("TG_CHAT_ID=1\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dataDir, "netwatch.json"), []byte("{}"), 0o600)

	raw, count, err := BuildBackupArchive(cfgPath, dataDir)
	if err != nil || count != 2 {
		t.Fatalf("BuildBackupArchive failed: count=%d err=%v", count, err)
	}

	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
	}
	if len(names) != 2 || names[0] != "config.env" || names[1] != "data/netwatch.json" {
		t.Fatalf("unexpected archive contents: %v", names)
	}
}
