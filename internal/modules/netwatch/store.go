package netwatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/sysutil"
)

const (
	maxDevices       = 500
	staleDeviceAfter = 30 * 24 * time.Hour
)

// DeviceRecord stores persistent metadata for a seen client.
type DeviceRecord struct {
	MAC       string    `json:"mac"`
	Name      string    `json:"name"`
	Alias     string    `json:"alias,omitempty"`
	IP        string    `json:"ip"`
	Vendor    string    `json:"vendor,omitempty"`
	Interface string    `json:"interface,omitempty"`
	Online    bool      `json:"online"`
	Muted     bool      `json:"muted,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// EffectiveName returns the custom alias if set, otherwise the discovered name or MAC.
func (d DeviceRecord) EffectiveName() string {
	if strings.TrimSpace(d.Alias) != "" {
		return strings.TrimSpace(d.Alias)
	}
	if d.Name != "" {
		return d.Name
	}
	return d.MAC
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

// QuietHours suppresses connect/disconnect notifications during [StartHour, EndHour).
type QuietHours struct {
	Enabled   bool `json:"enabled"`
	StartHour int  `json:"start_hour"`
	EndHour   int  `json:"end_hour"`
}

func defaultQuietHours() QuietHours {
	return QuietHours{
		Enabled:   false,
		StartHour: 23,
		EndHour:   8,
	}
}

// Active reports whether t falls within the quiet-hours window.
// When StartHour == EndHour, returns false so notifications cannot be muted 24/7 by accident.
func (q QuietHours) Active(t time.Time) bool {
	if !q.Enabled || q.StartHour == q.EndHour {
		return false
	}
	h := t.Local().Hour()
	if q.StartHour < q.EndHour {
		return h >= q.StartHour && h < q.EndHour
	}
	// Overnight window, e.g. 23:00 -> 08:00.
	return h >= q.StartHour || h < q.EndHour
}

type storeState struct {
	Devices map[string]DeviceRecord `json:"devices"`
	History []Event                 `json:"history"`
	Quiet   *QuietHours             `json:"quiet,omitempty"`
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
	return sysutil.WriteFileAtomic(s.path, data, 0o600)
}

// pruneOldDevicesLocked bounds Devices so randomized guest MACs cannot grow netwatch.json forever.
// Online, muted, and aliased devices are always preserved.
func (s *Store) pruneOldDevicesLocked(now time.Time) bool {
	if len(s.state.Devices) <= maxDevices {
		return false
	}
	var candidates []DeviceRecord
	for _, d := range s.state.Devices {
		if d.Online || d.Muted || strings.TrimSpace(d.Alias) != "" {
			continue
		}
		candidates = append(candidates, d)
	}
	if len(candidates) == 0 {
		return false
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].LastSeen.Before(candidates[j].LastSeen)
	})
	removed := false
	for _, d := range candidates {
		if len(s.state.Devices) <= maxDevices && now.Sub(d.LastSeen) < staleDeviceAfter {
			break
		}
		delete(s.state.Devices, d.MAC)
		delete(s.pending, d.MAC)
		removed = true
	}
	return removed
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

// MutedDevices returns all muted devices sorted alphabetically by name.
func (s *Store) MutedDevices() []DeviceRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []DeviceRecord
	for _, d := range s.state.Devices {
		if d.Muted {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].EffectiveName()) < strings.ToLower(out[j].EffectiveName())
	})
	return out
}

// SetAlias saves or clears (empty string) a custom display name for a device.
func (s *Store) SetAlias(mac, alias string) (DeviceRecord, error) {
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
	rec.Alias = strings.TrimSpace(alias)
	s.state.Devices[mac] = rec
	if err := s.saveLocked(); err != nil {
		return DeviceRecord{}, err
	}
	return rec, nil
}

// SetMuted updates the per-device notification mute flag and persists it.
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

// GetQuietHours returns the current quiet-hours configuration.
func (s *Store) GetQuietHours() QuietHours {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Quiet == nil {
		return defaultQuietHours()
	}
	return *s.state.Quiet
}

// SetQuietHours validates, updates, and persists quiet-hours settings.
func (s *Store) SetQuietHours(q QuietHours) (QuietHours, error) {
	q.StartHour = ((q.StartHour % 24) + 24) % 24
	q.EndHour = ((q.EndHour % 24) + 24) % 24

	s.mu.Lock()
	defer s.mu.Unlock()
	v := q
	s.state.Quiet = &v
	if err := s.saveLocked(); err != nil {
		return QuietHours{}, err
	}
	return v, nil
}

func (s *Store) addEventLocked(ev Event) {
	s.state.History = append([]Event{ev}, s.state.History...)
	if len(s.state.History) > s.limit {
		s.state.History = s.state.History[:s.limit]
	}
}
