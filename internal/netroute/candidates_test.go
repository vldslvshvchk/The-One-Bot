package netroute

import (
	"reflect"
	"testing"
)

func TestParseFWMarks(t *testing.T) {
	sample := `
0:      from all lookup local
1150:   from all fwmark 0xffffaaa lookup 4096
1151:   from all fwmark 0xffffaaa blackhole
1152:   from all fwmark 0xffffaab lookup 4098
1153:   from all fwmark 0xffffaab blackhole
1154:   from all fwmark 0xffffaac lookup 4100
1155:   from all fwmark 0x0 lookup 4102
1156:   from all fwmark 0x10/0x0 lookup 4104
1157:   from all fwmark 0xffffaaa lookup 4096
2154:   from 95.31.140.80 lookup 16386
32766:  from all lookup main
`
	got := ParseFWMarks(sample)
	want := []uint32{0xffffaaa, 0xffffaab, 0xffffaac}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseFWMarks() = %#v, want %#v", got, want)
	}
}

func TestParseTunnelInterfaces(t *testing.T) {
	sample := `
1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN
2: eth2: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc mq state UP
10: nwg0: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 state UNKNOWN
11: nwg1: <POINTOPOINT,NOARP> mtu 1420 state DOWN
12: nwg3: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 state UNKNOWN
13: opkgtun0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1500 state UNKNOWN
`
	got := ParseTunnelInterfaces(sample)
	want := []string{"nwg0", "nwg3", "opkgtun0"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseTunnelInterfaces() = %#v, want %#v", got, want)
	}
}

func TestBuildCandidatesAutoPrefersExplicit(t *testing.T) {
	rules := "1150: from all fwmark 0xffffaaa lookup 4096\n1152: from all fwmark 0xffffaab lookup 4098\n"
	links := "10: nwg3: <POINTOPOINT,UP,LOWER_UP> mtu 1420\n"

	got := BuildCandidates(ModeAuto, 0xffffaab, []string{"nwg3"}, rules, links)
	wantKeys := []string{
		"fwmark:268434091", // 0xffffaab
		"iface:nwg3",
		"direct",
		"fwmark:268434090", // 0xffffaaa
	}
	var gotKeys []string
	for _, r := range got {
		gotKeys = append(gotKeys, r.Key())
	}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("BuildCandidates() = %v, want %v", gotKeys, wantKeys)
	}
}

func TestParseMark(t *testing.T) {
	m, err := ParseMark("0xffffaaa")
	if err != nil || m != 0xffffaaa {
		t.Fatalf("ParseMark hex failed: m=%x err=%v", m, err)
	}
	if _, err := ParseMark("0x0"); err == nil {
		t.Fatal("expected error for zero mark")
	}
}
