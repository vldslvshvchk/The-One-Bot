package netwatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DeviceRecord stores persistent metadata for a seen client.
type DeviceRecord struct {
	MAC       string    `json:"mac"`
	Name      string    `json:"name"`
	IP        string    `json:"ip"`
	Vendor    string    `json:"vendor,omitempty"`
	Interface string    `json:"interface,omitempty"`
	Online    bool      `json:"online"`
	Muted     bool      `json:"muted,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// Event records a connect or disconnect transition.
type Event struct {
	Time  time.Time `json:"time"`
	MAC   string    `json:"mac"`
	Name  string    `json:"name"`
	IP    string    `json:"ip"`
	Type  string    `json:"type"` // "connect" | "disconnect"
	IsNew bool      `json:"is_new,omitempty"`
}

type storeState struct {
	Devices map[string]DeviceRecord `json:"devices"`
	History []Event                 `json:"history"`
}

// Store persists Net Watch state atomically to JSON.
type Store struct {
	mu      sync.Mutex
	path    string
	limit   int
	state   storeState
	pending map[string]time.Time // MAC -> first time seen absent (debounce)
}

// NewStore opens or initializes the state file inside dataDir.
func NewStore(dataDir string, historyLimit int) (*Store, error) {
	if historyLimit < 10 {
		historyLimit = 10
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir %q: %w", dataDir, err)
	}
	s := &Store{
		path:  filepath.Join(dataDir, "netwatch.json"),
		limit: historyLimit,
		state: storeState{
			Devices: make(map[string]DeviceRecord),
		},
		pending: make(map[string]time.Time),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read store %q: %w", s.path, err)
	}
	var st storeState
	if err := json.Unmarshal(raw, &st); err != nil {
		// Keep a backup of the corrupt file and start fresh.
		_ = os.Rename(s.path, s.path+".corrupt")
		return nil
	}
	if st.Devices == nil {
		st.Devices = make(map[string]DeviceRecord)
	}
	s.state = st
	return nil
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Snapshot returns copies of known devices and recent history (newest first).
func (s *Store) Snapshot() (map[string]DeviceRecord, []Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	devs := make(map[string]DeviceRecord, len(s.state.Devices))
	for k, v := range s.state.Devices {
		devs[k] = v
	}
	hist := make([]Event, len(s.state.History))
	copy(hist, s.state.History)
	return devs, hist
}

// GetDevice returns a single stored device record by MAC.
func (s *Store) GetDevice(mac string) (DeviceRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.state.Devices[mac]
	return d, ok
}

// SetMuted updates the per-device notification mute flag and persists it.
// Returns the new muted state.
func (s *Store) SetMuted(mac string, muted bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.state.Devices[mac]
	if !ok {
		rec = DeviceRecord{
			MAC:       mac,
			Name:      mac,
			FirstSeen: time.Now(),
		}
	}
	rec.Muted = muted
	s.state.Devices[mac] = rec
	if err := s.saveLocked(); err != nil {
		return false, err
	}
	return rec.Muted, nil
}

func (s *Store) addEventLocked(ev Event) {
	s.state.History = append([]Event{ev}, s.state.History...)
	if len(s.state.History) > s.limit {
		s.state.History = s.state.History[:s.limit]
	}
}
