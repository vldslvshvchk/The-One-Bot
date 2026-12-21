package ndmc

import "testing"

func TestParseVersionAndCPULoad(t *testing.T) {
	ver := ParseVersion(`
          release: 4.02.C.5.0-0
            title: 4.2.5
             arch: mips
            model: Keenetic Ultra
            hw_id: KN-1811
`)
	if ver.Model != "Keenetic Ultra" || ver.HWID != "KN-1811" || ver.Firmware != "4.2.5" || ver.Arch != "mips" {
		t.Fatalf("unexpected version: %+v", ver)
	}

	load, ok := ParseCPULoad("cpuload: 17\n")
	if !ok || load != 17 {
		t.Fatalf("expected cpuload=17, got %d (ok=%v)", load, ok)
	}
}

func TestMemUsedKB(t *testing.T) {
	s := SystemStats{MemTotalKB: 512000, MemAvailKB: 300000}
	if got := s.MemUsedKB(); got != 212000 {
		t.Fatalf("expected 212000, got %d", got)
	}
}
