package vpn

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type storeState struct {
	Watched map[string]bool `json:"watched"`
}

// Store persists the set of VPN interface IDs with notifications enabled.
type Store struct {
	mu    sync.Mutex
	path  string
	state storeState
}

// NewStore opens or creates dataDir/vpnwatch.json.
func NewStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create vpn data dir: %w", err)
	}
	s := &Store{
		path: filepath.Join(dataDir, "vpnwatch.json"),
		state: storeState{
			Watched: make(map[string]bool),
		},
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
		return err
	}
	var st storeState
	if err := json.Unmarshal(raw, &st); err != nil {
		_ = os.Rename(s.path, s.path+".corrupt")
		return nil
	}
	if st.Watched == nil {
		st.Watched = make(map[string]bool)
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

// IsWatched reports whether notifications are enabled for the interface ID.
func (s *Store) IsWatched(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Watched[id]
}

// SetWatched enables or disables notifications for an interface ID and persists it.
func (s *Store) SetWatched(id string, watched bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if watched {
		s.state.Watched[id] = true
	} else {
		delete(s.state.Watched, id)
	}
	return s.saveLocked()
}

// WatchedSnapshot returns a copy of the watched interface map.
func (s *Store) WatchedSnapshot() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]bool, len(s.state.Watched))
	for k, v := range s.state.Watched {
		if v {
			out[k] = true
		}
	}
	return out
}
