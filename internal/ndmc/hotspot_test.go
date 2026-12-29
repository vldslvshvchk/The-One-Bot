package ndmc

import "testing"

func TestParseHotspot(t *testing.T) {
	sample := `
host:
     mac: AA:BB:CC:DD:EE:FF
     ip: 192.168.1.10
     hostname: phone
     name: My Phone
     interface:
         id: Bridge0
         name: Home
         description: Home network
     active: yes
     access: permit
     ssid: MyWiFi
     rssi: -52
     txrate: 433
     uptime: 3600
     rxbytes: 1024
     txbytes: 2048
     ssdp:
         manufacturer: Acme
host:
     mac: 11:22:33:44:55:66
     ip: 192.168.1.20
     active: no
     access: deny
`
	hosts := ParseHotspot(sample)
	if len(hosts) != 2 {
		t.Fatalf("expected 2 hosts, got %d", len(hosts))
	}

	h := hosts["aa:bb:cc:dd:ee:ff"]
	if h.Name != "My Phone" {
		t.Fatalf("expected host name 'My Phone', got %q", h.Name)
	}
	if h.Interface != "Home" {
		t.Fatalf("expected interface 'Home', got %q", h.Interface)
	}
	if !h.Active || h.Access != "permit" || h.SSID != "MyWiFi" || h.RSSI != -52 || h.Vendor != "Acme" {
		t.Fatalf("unexpected host fields: %+v", h)
	}

	h2 := hosts["11:22:33:44:55:66"]
	if h2.Active || h2.Access != "deny" {
		t.Fatalf("unexpected second host fields: %+v", h2)
	}
}

func TestParseHotspotEdgeCases(t *testing.T) {
	sample := `
host:
     mac: 22:33:44:55:66:77
     name: dev host: lab
     interface:
         id: Bridge0
         name: Home
     rxbytes: 4096
     uptime: 120
     ssdp:
         manufacturer: TestCorp
         uptime: 99999
`
	hosts := ParseHotspot(sample)
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %d: %+v", len(hosts), hosts)
	}
	h := hosts["22:33:44:55:66:77"]
	if h.Name != "dev host: lab" {
		t.Fatalf("name containing 'host:' was corrupted: %q", h.Name)
	}
	if h.Interface != "Home" || h.RxBytes != 4096 || h.Uptime != 120 || h.Vendor != "TestCorp" {
		t.Fatalf("unexpected parsed host: %+v", h)
	}
}

func TestValidMAC(t *testing.T) {
	if !ValidMAC("aa:bb:cc:dd:ee:ff") {
		t.Fatal("expected valid MAC")
	}
	if ValidMAC("aa:bb:cc:dd:ee:ff; reboot") {
		t.Fatal("expected invalid MAC")
	}
}
