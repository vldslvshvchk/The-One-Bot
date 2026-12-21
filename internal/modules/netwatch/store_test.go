package netwatch

import "testing"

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
	if _, err := s2.SetMuted(mac, false); err != nil {
		t.Fatalf("SetMuted(false) failed: %v", err)
	}
	dev, _ = s2.GetDevice(mac)
	if dev.Muted {
		t.Fatalf("expected muted=false after unmute")
	}
}
