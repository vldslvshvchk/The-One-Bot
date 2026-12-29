package netwatch

import (
	"fmt"
	"testing"
	"time"
)

func TestStoreSetMutedPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, 20)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	mac := "aa:bb:cc:dd:ee:ff"
	if _, err := s.SetMuted(mac, true); err != nil {
		t.Fatalf("SetMuted(true) failed: %v", err)
	}

	s2, err := NewStore(dir, 20)
	if err != nil {
		t.Fatalf("reopen NewStore failed: %v", err)
	}
	dev, ok := s2.GetDevice(mac)
	if !ok || !dev.Muted {
		t.Fatalf("expected persisted muted=true, got ok=%v dev=%+v", ok, dev)
	}
	if len(s2.MutedDevices()) != 1 {
		t.Fatalf("expected 1 muted device, got %d", len(s2.MutedDevices()))
	}
	if _, err := s2.SetMuted(mac, false); err != nil {
		t.Fatalf("SetMuted(false) failed: %v", err)
	}
	dev, _ = s2.GetDevice(mac)
	if dev.Muted {
		t.Fatalf("expected muted=false after unmute")
	}
	if len(s2.MutedDevices()) != 0 {
		t.Fatalf("expected 0 muted devices, got %d", len(s2.MutedDevices()))
	}
}

func TestQuietHoursActiveAndPersist(t *testing.T) {
	atHour := func(h int) time.Time {
		return time.Date(2026, 12, 29, h, 30, 0, 0, time.Local)
	}

	overnight := QuietHours{Enabled: true, StartHour: 23, EndHour: 8}
	if !overnight.Active(atHour(23)) || !overnight.Active(atHour(3)) || overnight.Active(atHour(8)) || overnight.Active(atHour(15)) {
		t.Fatalf("unexpected overnight quiet hours behavior")
	}

	daytime := QuietHours{Enabled: true, StartHour: 9, EndHour: 17}
	if !daytime.Active(atHour(10)) || daytime.Active(atHour(17)) || daytime.Active(atHour(2)) {
		t.Fatalf("unexpected daytime quiet hours behavior")
	}

	same := QuietHours{Enabled: true, StartHour: 12, EndHour: 12}
	if same.Active(atHour(12)) {
		t.Fatal("equal start/end should not mute 24/7")
	}

	dir := t.TempDir()
	s, err := NewStore(dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.SetQuietHours(QuietHours{Enabled: true, StartHour: -1, EndHour: 25})
	if err != nil {
		t.Fatal(err)
	}
	if saved.StartHour != 23 || saved.EndHour != 1 {
		t.Fatalf("expected wrapped hours 23..1, got %d..%d", saved.StartHour, saved.EndHour)
	}
	s2, err := NewStore(dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	got := s2.GetQuietHours()
	if !got.Enabled || got.StartHour != 23 || got.EndHour != 1 {
		t.Fatalf("unexpected reloaded quiet hours: %+v", got)
	}
}

func TestStoreSetAlias(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	mac := "11:22:33:44:55:66"
	rec, err := s.SetAlias(mac, "Smart TV")
	if err != nil || rec.EffectiveName() != "Smart TV" {
		t.Fatalf("unexpected alias result: rec=%+v err=%v", rec, err)
	}
	s2, _ := NewStore(dir, 20)
	got, ok := s2.GetDevice(mac)
	if !ok || got.EffectiveName() != "Smart TV" {
		t.Fatalf("expected persisted alias, got %+v", got)
	}
	rec, err = s2.SetAlias(mac, "")
	if err != nil || rec.Alias != "" || rec.EffectiveName() != mac {
		t.Fatalf("expected cleared alias, got %+v err=%v", rec, err)
	}
}

func TestPruneOldDevicesLocked(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < maxDevices+20; i++ {
		mac := fmt.Sprintf("02:00:00:00:%02x:%02x", i/256, i%256)
		s.state.Devices[mac] = DeviceRecord{
			MAC:      mac,
			Online:   false,
			LastSeen: now.Add(-time.Duration(i) * time.Hour),
		}
	}
	// Preserve muted, aliased, and online devices even if very old.
	s.state.Devices["aa:00:00:00:00:01"] = DeviceRecord{MAC: "aa:00:00:00:00:01", Muted: true, LastSeen: now.Add(-365 * 24 * time.Hour)}
	s.state.Devices["aa:00:00:00:00:02"] = DeviceRecord{MAC: "aa:00:00:00:00:02", Alias: "Keep", LastSeen: now.Add(-365 * 24 * time.Hour)}
	s.state.Devices["aa:00:00:00:00:03"] = DeviceRecord{MAC: "aa:00:00:00:00:03", Online: true, LastSeen: now.Add(-365 * 24 * time.Hour)}

	if !s.pruneOldDevicesLocked(now) {
		t.Fatal("expected pruneOldDevicesLocked to remove stale entries")
	}
	if len(s.state.Devices) > maxDevices {
		t.Fatalf("expected <= %d devices after prune, got %d", maxDevices, len(s.state.Devices))
	}
	for _, keep := range []string{"aa:00:00:00:00:01", "aa:00:00:00:00:02", "aa:00:00:00:00:03"} {
		if _, ok := s.state.Devices[keep]; !ok {
			t.Fatalf("expected protected device %s to be preserved", keep)
		}
	}
}
