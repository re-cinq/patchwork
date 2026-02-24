// Package blob provides a content-addressed blob store for file contents and diffs.
package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Store is a content-addressed blob store. Files are stored by SHA-256 hash
// in a two-level directory structure: {hash[0:2]}/{hash[2:4]}/{hash}.
type Store struct {
	root string
	mu   sync.RWMutex
}

// NewStore creates a new blob store rooted at the given directory.
func NewStore(root string) (*Store, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("blob: create root: %w", err)
	}
	return &Store{root: root}, nil
}

// Hash computes the SHA-256 hash of the given data and returns it as a hex string.
func Hash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// Put stores data and returns its content hash. If the blob already exists, this is a no-op.
func (s *Store) Put(data []byte) (string, error) {
	hash := Hash(data)

	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.path(hash)
	if _, err := os.Stat(p); err == nil {
		return hash, nil // already exists
	}

	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("blob: mkdir %s: %w", dir, err)
	}

	// Write to temp file then rename for atomicity.
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", fmt.Errorf("blob: write tmp: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("blob: rename: %w", err)
	}

	return hash, nil
}

// Get retrieves a blob by its content hash. Returns os.ErrNotExist if not found.
func (s *Store) Get(hash string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(s.path(hash))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("blob: not found: %s", hash)
		}
		return nil, fmt.Errorf("blob: read %s: %w", hash, err)
	}
	return data, nil
}

// Has checks whether a blob exists without reading its contents.
func (s *Store) Has(hash string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := os.Stat(s.path(hash))
	return err == nil
}

// PutStream stores data from a reader and returns its content hash.
func (s *Store) PutStream(r io.Reader) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", fmt.Errorf("blob: read stream: %w", err)
	}
	return s.Put(data)
}

// Delete removes a blob by hash. Returns nil if the blob doesn't exist.
func (s *Store) Delete(hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.path(hash)
	err := os.Remove(p)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("blob: delete %s: %w", hash, err)
	}
	return nil
}

// path returns the filesystem path for a given hash.
func (s *Store) path(hash string) string {
	if len(hash) < 4 {
		return filepath.Join(s.root, hash)
	}
	return filepath.Join(s.root, hash[0:2], hash[2:4], hash)
}
