// Package config provides persistent configuration for Patchwork repositories.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Config holds all persistent configuration for a Patchwork repository.
type Config struct {
	// Queue configuration.
	TestCmd        string `json:"test_cmd,omitempty"`
	TestDir        string `json:"test_dir,omitempty"`
	MaxSpeculative int    `json:"max_speculative,omitempty"`

	// Snapshot configuration.
	SnapshotInterval uint64 `json:"snapshot_interval,omitempty"`

	// Default agent ID for CLI operations.
	DefaultAgent string `json:"default_agent,omitempty"`

	// Default target branch for new changes.
	DefaultTarget string `json:"default_target,omitempty"`

	// Auto-sync: whether new workspaces should auto-sync on main advance.
	AutoSync bool `json:"auto_sync,omitempty"`

	// Serve address for the API server.
	ServeAddr string `json:"serve_addr,omitempty"`
}

// Store manages reading and writing configuration to disk.
type Store struct {
	path string
	mu   sync.Mutex
	cfg  Config
}

// NewStore opens or creates a config store at the given .patchwork directory.
func NewStore(pwDir string) (*Store, error) {
	path := filepath.Join(pwDir, "config.json")
	s := &Store{path: path}

	// Try to load existing config.
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// No config yet — use defaults.
			s.cfg = defaults()
			return s, nil
		}
		return nil, fmt.Errorf("config: read: %w", err)
	}

	if err := json.Unmarshal(data, &s.cfg); err != nil {
		return nil, fmt.Errorf("config: parse: %w", err)
	}

	return s, nil
}

// defaults returns sensible default configuration values.
func defaults() Config {
	return Config{
		SnapshotInterval: 100,
		DefaultTarget:    "main",
		DefaultAgent:     "default",
		ServeAddr:        ":8080",
	}
}

// Get returns the current configuration.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Set updates the configuration and persists it to disk.
func (s *Store) Set(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.cfg = cfg
	return s.save()
}

// Update applies a function to the config and saves it.
func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	fn(&s.cfg)
	return s.save()
}

func (s *Store) save() error {
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(s.path, data, 0o644); err != nil {
		return fmt.Errorf("config: write: %w", err)
	}
	return nil
}
