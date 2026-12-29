package ndmc

import "testing"

func TestParseInterfacesAndFilterVPN(t *testing.T) {
	sample := `
Interface, name = "Bridge0":
             id: Bridge0
          index: 0
 interface-name: Home
           type: Bridge
    description: Home network
           link: up
      connected: yes
          state: up
        address: 192.168.1.1

Interface, name = "Wireguard3":
             id: Wireguard3
          index: 3
 interface-name: Wireguard3
           type: Wireguard
    description: Main WG
           link: up
      connected: yes
          state: up
        address: 10.56.73.2
         uptime: 7200
      wireguard:
           public-key: abc123
                state: down
          description: ignored nested

Interface, name = "OpkgTun0":
             id: OpkgTun0
          index: 0
           type: OpkgTun
    description: Backup Tun
           link: down
      connected: no
          state: down
`
	all := ParseInterfaces(sample)
	if len(all) != 3 {
		t.Fatalf("expected 3 interfaces, got %d", len(all))
	}

	var vpns []Interface
	for _, i := range all {
		if i.IsVPN() {
			vpns = append(vpns, i)
		}
	}
	if len(vpns) != 2 {
		t.Fatalf("expected 2 VPN interfaces, got %d: %+v", len(vpns), vpns)
	}

	wg := vpns[1] // sorted: OpkgTun0, Wireguard3
	if wg.ID != "Wireguard3" || wg.Description != "Main WG" || !wg.IsUp() || wg.Address != "10.56.73.2" {
		t.Fatalf("unexpected Wireguard3: %+v", wg)
	}
	if wg.State != "up" {
		t.Fatalf("nested wireguard state leaked into top-level state: %q", wg.State)
	}
	if vpns[0].ID != "OpkgTun0" || vpns[0].IsUp() {
		t.Fatalf("unexpected OpkgTun0: %+v", vpns[0])
	}
}

func TestValidInterfaceID(t *testing.T) {
	if !ValidInterfaceID("Wireguard3") || !ValidInterfaceID("OpkgTun0") {
		t.Fatal("expected valid interface IDs")
	}
	if ValidInterfaceID("Wireguard3; reboot") || ValidInterfaceID("../etc") || ValidInterfaceID("") {
		t.Fatal("expected invalid interface IDs")
	}
}

func TestFormatWiFiTemps(t *testing.T) {
	sample := `
Interface, name = "WifiMaster0":
             id: WifiMaster0
           type: WifiMaster
    temperature: 51

Interface, name = "WifiMaster1":
             id: WifiMaster1
           type: WifiMaster
    temperature: 58
`
	if got := FormatWiFiTemps(ParseInterfaces(sample)); got != "2.4G 51°C • 5G 58°C" {
		t.Fatalf("got %q, want %q", got, "2.4G 51°C • 5G 58°C")
	}

	same := []Interface{
		{ID: "WifiMaster0", Type: "WifiMaster", Temperature: 54, HasTemp: true},
		{ID: "WifiMaster1", Type: "WifiMaster", Temperature: 54, HasTemp: true},
	}
	if got := FormatWiFiTemps(same); got != "54°C" {
		t.Fatalf("got %q, want 54°C", got)
	}

	units := `
Interface, name = "WifiMaster0":
             id: WifiMaster0
           type: WifiMaster
    temperature: 51.6°C

Interface, name = "WifiMaster1":
             id: WifiMaster1
           type: WifiMaster
    temperature: 58C
`
	if got := FormatWiFiTemps(ParseInterfaces(units)); got != "2.4G 52°C • 5G 58°C" {
		t.Fatalf("got %q, want %q", got, "2.4G 52°C • 5G 58°C")
	}
}
