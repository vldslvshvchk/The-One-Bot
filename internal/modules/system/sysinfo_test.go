package system

import "testing"

func TestParseDefaultRouteIface(t *testing.T) {
	tbl := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask
br0	0001A8C0	00000000	0001	0	0	0	00FFFFFF
eth3	00000000	0101A8C0	0003	0	0	0	00000000
`
	if got := ParseDefaultRouteIface(tbl); got != "eth3" {
		t.Fatalf("ParseDefaultRouteIface() = %q, want eth3", got)
	}
}

func TestParseCPUModel(t *testing.T) {
	mips := "system type\t\t: MediaTek MT7621 SoC\nprocessor\t\t: 0\n"
	if got := ParseCPUModel(mips); got != "MediaTek MT7621 SoC" {
		t.Fatalf("mips cpu model = %q", got)
	}
	arm := "Processor\t: ARMv7\nmodel name\t: ARMv7 Processor rev 4\n"
	if got := ParseCPUModel(arm); got != "ARMv7 Processor rev 4" {
		t.Fatalf("arm cpu model = %q", got)
	}
}

func TestCountSSHConns(t *testing.T) {
	sample := `  sl  local_address rem_address   st
   0: 0101A8C0:0016 0A01A8C0:C123 01
   1: 0101A8C0:00DE 0A01A8C0:C124 01
   2: 0101A8C0:0016 00000000:0000 0A
   3: 0101A8C0:0050 0A01A8C0:C125 01
`
	if got := CountSSHConns(sample); got != 2 {
		t.Fatalf("CountSSHConns() = %d, want 2", got)
	}
}

func TestParseOpkgStatus(t *testing.T) {
	sample := `Package: hrneo
Version: 3.24.2-1
Status: install user installed

Package: hrweb
Version: 1.68.0-1
Status: install ok installed

Package: oldpkg
Version: 0.1
Status: deinstall ok config-files
`
	vers, count := ParseOpkgStatus(sample)
	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
	if vers["hrneo"] != "3.24.2-1" || vers["hrweb"] != "1.68.0-1" {
		t.Fatalf("unexpected versions: %+v", vers)
	}
}

func TestParseDistro(t *testing.T) {
	if got := ParseDistro("PRETTY_NAME=\"Entware 2026.11\"\n"); got != "Entware 2026.11" {
		t.Fatalf("got %q", got)
	}
	if got := ParseDistro("release=2026.11\n"); got != "Entware 2026.11" {
		t.Fatalf("got %q", got)
	}
}

func TestFilterInstalledServicesHidesMissing(t *testing.T) {
	pkgs := map[string]string{
		"hrneo": "3.24.2-1",
		"xray":  "1.8.0-1",
	}
	running := map[string]uint64{
		"hrneo": 1200,
	}
	noFiles := func(_ []string) bool { return false }

	rows := filterInstalledServices(pkgs, running, noFiles)
	if len(rows) != 2 {
		t.Fatalf("expected 2 installed services, got %d: %+v", len(rows), rows)
	}
	if rows[0].Name != "hrneo" || !rows[0].Running || rows[0].Version != "3.24.2-1" {
		t.Fatalf("unexpected row[0]: %+v", rows[0])
	}
	if rows[1].Name != "xray" || rows[1].Running || rows[1].Version != "1.8.0-1" {
		t.Fatalf("unexpected row[1]: %+v", rows[1])
	}
}
