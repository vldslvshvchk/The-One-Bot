package system

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type stateFile struct {
	LastBootID     string `json:"last_boot_id,omitempty"`
	RebootNotify   *bool  `json:"reboot_notify,omitempty"`
	ResourceAlerts *bool  `json:"resource_alerts,omitempty"`
}

// State persists the last seen kernel boot_id and reboot notification toggle.
type State struct {
	mu   sync.Mutex
	path string
	data stateFile
}

// NewState opens or initializes dataDir/system.json.
func NewState(dataDir string) (*State, error) {
	if dataDir == "" {
		return &State{}, nil
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create system data dir: %w", err)
	}
	s := &State{
		path: filepath.Join(dataDir, "system.json"),
	}
	s.load()
	return s, nil
}

func (s *State) load() {
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var st stateFile
	if json.Unmarshal(raw, &st) == nil {
		s.data = st
	}
}

func (s *State) saveLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// RebootNotifyEnabled returns whether router reboot alerts are enabled (default true).
func (s *State) RebootNotifyEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.RebootNotify == nil {
		return true
	}
	return *s.data.RebootNotify
}

// SetRebootNotify updates and persists the reboot alert preference.
func (s *State) SetRebootNotify(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := enabled
	s.data.RebootNotify = &v
	return s.saveLocked()
}

// ResourceAlertsEnabled returns whether temperature/RAM/disk alerts are enabled (default true).
func (s *State) ResourceAlertsEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ResourceAlerts == nil {
		return true
	}
	return *s.data.ResourceAlerts
}

// SetResourceAlerts updates and persists the resource alert toggle.
func (s *State) SetResourceAlerts(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := enabled
	s.data.ResourceAlerts = &v
	return s.saveLocked()
}

// CheckBootID compares currentBootID with the stored boot_id.
// Returns shouldNotify=true only when a previous boot_id was recorded, the ID changed,
// and reboot notifications are enabled. On the very first run it stores currentBootID silently.
func (s *State) CheckBootID(currentBootID string) (shouldNotify bool, err error) {
	currentBootID = strings.TrimSpace(currentBootID)
	if currentBootID == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.data.LastBootID
	if prev == "" {
		s.data.LastBootID = currentBootID
		return false, s.saveLocked()
	}
	if prev == currentBootID {
		return false, nil
	}
	notify := s.data.RebootNotify == nil || *s.data.RebootNotify
	if !notify {
		s.data.LastBootID = currentBootID
		return false, s.saveLocked()
	}
	return true, nil
}

// MarkBootID records currentBootID after a reboot notification was delivered.
func (s *State) MarkBootID(currentBootID string) error {
	currentBootID = strings.TrimSpace(currentBootID)
	if currentBootID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.LastBootID = currentBootID
	return s.saveLocked()
}

func readBootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
