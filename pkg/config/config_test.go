package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewStoreDefaults(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	cfg := s.Get()
	if cfg.SnapshotInterval != 100 {
		t.Fatalf("snapshot_interval: got %d, want 100", cfg.SnapshotInterval)
	}
	if cfg.DefaultTarget != "main" {
		t.Fatalf("default_target: got %q, want main", cfg.DefaultTarget)
	}
	if cfg.DefaultAgent != "default" {
		t.Fatalf("default_agent: got %q, want default", cfg.DefaultAgent)
	}
}

func TestStoreSetAndReload(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Update configuration.
	err = s.Update(func(c *Config) {
		c.TestCmd = "go test ./..."
		c.MaxSpeculative = 4
		c.AutoSync = true
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify the file exists.
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal("config.json should exist after Set")
	}

	// Re-open and verify values persisted.
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	cfg := s2.Get()
	if cfg.TestCmd != "go test ./..." {
		t.Fatalf("test_cmd: got %q", cfg.TestCmd)
	}
	if cfg.MaxSpeculative != 4 {
		t.Fatalf("max_speculative: got %d, want 4", cfg.MaxSpeculative)
	}
	if !cfg.AutoSync {
		t.Fatal("auto_sync should be true")
	}
}

func TestStoreFullRoundtrip(t *testing.T) {
	dir := t.TempDir()

	cfg := Config{
		TestCmd:          "make test",
		TestDir:          "/tmp/test",
		MaxSpeculative:   3,
		SnapshotInterval: 50,
		DefaultAgent:     "ai-agent",
		DefaultTarget:    "develop",
		AutoSync:         true,
		ServeAddr:        ":9090",
	}

	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set(cfg); err != nil {
		t.Fatal(err)
	}

	// Re-open.
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := s2.Get()
	if got.TestCmd != "make test" {
		t.Fatalf("test_cmd: got %q", got.TestCmd)
	}
	if got.TestDir != "/tmp/test" {
		t.Fatalf("test_dir: got %q", got.TestDir)
	}
	if got.MaxSpeculative != 3 {
		t.Fatalf("max_speculative: got %d", got.MaxSpeculative)
	}
	if got.SnapshotInterval != 50 {
		t.Fatalf("snapshot_interval: got %d", got.SnapshotInterval)
	}
	if got.DefaultAgent != "ai-agent" {
		t.Fatalf("default_agent: got %q", got.DefaultAgent)
	}
	if got.DefaultTarget != "develop" {
		t.Fatalf("default_target: got %q", got.DefaultTarget)
	}
	if !got.AutoSync {
		t.Fatal("auto_sync should be true")
	}
	if got.ServeAddr != ":9090" {
		t.Fatalf("serve_addr: got %q", got.ServeAddr)
	}
}
