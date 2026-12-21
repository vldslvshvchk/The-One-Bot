package vpn

import "testing"

func TestStoreWatchedPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	if s.IsWatched("Wireguard3") {
		t.Fatal("expected unwatched by default")
	}
	if err := s.SetWatched("Wireguard3", true); err != nil {
		t.Fatalf("SetWatched(true) failed: %v", err)
	}

	s2, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reopen NewStore failed: %v", err)
	}
	if !s2.IsWatched("Wireguard3") {
		t.Fatal("expected persisted watched=true")
	}
	if err := s2.SetWatched("Wireguard3", false); err != nil {
		t.Fatalf("SetWatched(false) failed: %v", err)
	}
	if s2.IsWatched("Wireguard3") {
		t.Fatal("expected watched=false after disable")
	}
}
