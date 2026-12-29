package system

import "testing"

func TestStateCheckBootID(t *testing.T) {
	dir := t.TempDir()
	s, err := NewState(dir)
	if err != nil {
		t.Fatalf("NewState failed: %v", err)
	}

	// First run: save silently without alerting.
	notify, err := s.CheckBootID("boot-1")
	if err != nil || notify {
		t.Fatalf("first run: notify=%v err=%v, want false, nil", notify, err)
	}

	// Same boot ID (e.g. bot restart or update): do not alert.
	s2, err := NewState(dir)
	if err != nil {
		t.Fatalf("reopen NewState failed: %v", err)
	}
	notify, err = s2.CheckBootID("boot-1")
	if err != nil || notify {
		t.Fatalf("same boot_id: notify=%v err=%v, want false, nil", notify, err)
	}

	// Different boot ID (actual router reboot): alert!
	notify, err = s2.CheckBootID("boot-2")
	if err != nil || !notify {
		t.Fatalf("changed boot_id: notify=%v err=%v, want true, nil", notify, err)
	}

	// After marking delivered, same boot ID no longer alerts.
	if err := s2.MarkBootID("boot-2"); err != nil {
		t.Fatalf("MarkBootID failed: %v", err)
	}
	notify, err = s2.CheckBootID("boot-2")
	if err != nil || notify {
		t.Fatalf("after MarkBootID: notify=%v err=%v, want false, nil", notify, err)
	}

	// Disabled reboot notifications: suppress alert and advance boot_id.
	if err := s2.SetRebootNotify(false); err != nil {
		t.Fatalf("SetRebootNotify(false) failed: %v", err)
	}
	notify, err = s2.CheckBootID("boot-3")
	if err != nil || notify {
		t.Fatalf("muted reboot: notify=%v err=%v, want false, nil", notify, err)
	}

	// Re-enable and verify boot-3 was recorded (no stale alert).
	if err := s2.SetRebootNotify(true); err != nil {
		t.Fatalf("SetRebootNotify(true) failed: %v", err)
	}
	notify, err = s2.CheckBootID("boot-3")
	if err != nil || notify {
		t.Fatalf("re-enabled same boot_id: notify=%v err=%v, want false, nil", notify, err)
	}
}

func TestStateAdjustTempThresholds(t *testing.T) {
	dir := t.TempDir()
	s, err := NewState(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Lower max from 75 down to 68 -> clear (70) must drop below 68.
	maxC, clearC, err := s.AdjustTempMax(-7)
	if err != nil || maxC != 68 || clearC != 67 {
		t.Fatalf("got max=%d clear=%d err=%v, want 68, 67", maxC, clearC, err)
	}

	// Raising clear above max-1 clamps at max-1 (67).
	maxC, clearC, err = s.AdjustTempClear(10)
	if err != nil || maxC != 68 || clearC != 67 {
		t.Fatalf("got max=%d clear=%d err=%v, want 68, 67", maxC, clearC, err)
	}

	// Persists across reload.
	s2, _ := NewState(dir)
	cfg := s2.AlertConfig()
	if cfg.TempMaxC != 68 || cfg.TempClearC != 67 {
		t.Fatalf("unexpected reloaded AlertConfig: %+v", cfg)
	}
}
