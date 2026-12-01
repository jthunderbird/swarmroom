// Package config stores swarmroom's settings in the user's config folder
// (~/.config/swarmroom/config.json on Linux, %AppData%\swarmroom\config.json on Windows).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

// Config is the saved state.
type Config struct {
	Hosts []hosts.Host `json:"hosts"`
	// RemoteControlDefault is the starting value of the Remote Control switch for new sessions.
	RemoteControlDefault bool `json:"remoteControlDefault"`
	// Token protects the web UI; anyone with it can run commands as you.
	Token string `json:"token"`
}

// Store is a Config plus where it lives.
type Store struct {
	mu   sync.Mutex
	path string
	c    Config
}

// Dir returns swarmroom's config folder.
func Dir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "swarmroom")
}

// CacheDir returns swarmroom's cache folder.
func CacheDir() string {
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "swarmroom")
}

// Load reads the config, creating it with defaults the first time.
func Load(path string) (*Store, error) {
	s := &Store{path: path, c: Config{RemoteControlDefault: true}}
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &s.c); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if s.c.Token == "" {
		t := make([]byte, 16)
		_, _ = rand.Read(t)
		s.c.Token = hex.EncodeToString(t)
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Get returns a copy of the config.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.c
	c.Hosts = append([]hosts.Host(nil), s.c.Hosts...)
	return c
}

// Update changes the config and saves it.
func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.c)
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s.c, "", "  ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// AllHosts returns this computer followed by the configured SSH hosts.
func (s *Store) AllHosts() []hosts.Host {
	c := s.Get()
	name, _ := os.Hostname()
	if name == "" {
		name = "This computer"
	}
	return append([]hosts.Host{{ID: hosts.LocalID, Name: name}}, c.Hosts...)
}
