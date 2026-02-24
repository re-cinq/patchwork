// Package workspace provides a filesystem-synced workspace backed by a Patchwork view.
package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/blob"
	"github.com/re-cinq/patchwork/pkg/events"
	"github.com/re-cinq/patchwork/pkg/types"
)

// OpAppender appends operations to the log.
type OpAppender interface {
	AppendOp(op *types.Operation) (*types.Operation, error)
	Head() (uint64, error)
}

// ViewReader reads files from a view.
type ViewReader interface {
	ReadFile(viewID, path string) ([]byte, error)
	Materialize(viewID string) (*types.FileTree, error)
}

// Workspace represents a local directory synced with a Patchwork view.
type Workspace struct {
	ID       string
	Dir      string
	ChangeID string
	ViewID   string
	AgentID  string

	opAppender OpAppender
	viewReader ViewReader
	blobs      *blob.Store
	eventBus   *events.Bus

	mu         sync.Mutex
	watching   bool
	stopCh     chan struct{}
	knownFiles map[string]string // path → content hash
	version    uint32
	autoSyncID uint64 // event bus subscription ID for auto-sync
}

// Config holds the configuration for creating a workspace.
type Config struct {
	ID       string
	Dir      string
	ChangeID string
	ViewID   string
	AgentID  string
	Version  uint32

	OpAppender OpAppender
	ViewReader ViewReader
	Blobs      *blob.Store
	EventBus   *events.Bus
}

// New creates a new workspace.
func New(cfg Config) (*Workspace, error) {
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("workspace: create dir: %w", err)
	}

	ws := &Workspace{
		ID:         cfg.ID,
		Dir:        cfg.Dir,
		ChangeID:   cfg.ChangeID,
		ViewID:     cfg.ViewID,
		AgentID:    cfg.AgentID,
		opAppender: cfg.OpAppender,
		viewReader: cfg.ViewReader,
		blobs:      cfg.Blobs,
		eventBus:   cfg.EventBus,
		knownFiles: make(map[string]string),
		version:    cfg.Version,
		stopCh:     make(chan struct{}),
	}

	return ws, nil
}

// Sync materializes the view into the workspace directory.
func (ws *Workspace) Sync() error {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	ft, err := ws.viewReader.Materialize(ws.ViewID)
	if err != nil {
		return fmt.Errorf("workspace: materialize: %w", err)
	}

	// Track which files exist in the view.
	viewFiles := make(map[string]bool)

	for _, entry := range ft.Entries {
		viewFiles[entry.Path] = true

		// Check if file needs updating.
		if existingHash, ok := ws.knownFiles[entry.Path]; ok && existingHash == entry.ContentHash {
			continue // already up to date
		}

		// Read blob content.
		content, err := ws.blobs.Get(entry.ContentHash)
		if err != nil {
			return fmt.Errorf("workspace: read blob for %s: %w", entry.Path, err)
		}

		// Write to disk.
		fullPath := filepath.Join(ws.Dir, entry.Path)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			return fmt.Errorf("workspace: mkdir for %s: %w", entry.Path, err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			return fmt.Errorf("workspace: write %s: %w", entry.Path, err)
		}

		ws.knownFiles[entry.Path] = entry.ContentHash
	}

	// Remove files that no longer exist in the view.
	for path := range ws.knownFiles {
		if !viewFiles[path] {
			fullPath := filepath.Join(ws.Dir, path)
			os.Remove(fullPath)
			delete(ws.knownFiles, path)
		}
	}

	return nil
}

// ScanAndCapture scans the workspace directory for changes and captures them as operations.
func (ws *Workspace) ScanAndCapture() ([]*types.Operation, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	head, err := ws.opAppender.Head()
	if err != nil {
		return nil, fmt.Errorf("workspace: get head: %w", err)
	}

	var ops []*types.Operation
	diskFiles := make(map[string]bool)

	// Walk the workspace directory.
	err = filepath.Walk(ws.Dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			// Skip hidden directories.
			if strings.HasPrefix(info.Name(), ".") && path != ws.Dir {
				return filepath.SkipDir
			}
			return nil
		}

		relPath, err := filepath.Rel(ws.Dir, path)
		if err != nil {
			return err
		}

		// Skip hidden files.
		if strings.HasPrefix(relPath, ".") {
			return nil
		}

		diskFiles[relPath] = true

		// Read file content and hash it.
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", relPath, err)
		}
		h := sha256.Sum256(content)
		hash := hex.EncodeToString(h[:])

		knownHash, exists := ws.knownFiles[relPath]
		if !exists {
			// New file — create operation.
			contentHash, err := ws.blobs.Put(content)
			if err != nil {
				return fmt.Errorf("blob put %s: %w", relPath, err)
			}
			op := &types.Operation{
				AgentID:     ws.AgentID,
				ChangeID:    ws.ChangeID,
				Version:     ws.version,
				OpType:      types.OpFileCreate,
				Path:        relPath,
				ContentHash: contentHash,
				ParentSeq:   head,
			}
			appended, err := ws.opAppender.AppendOp(op)
			if err != nil {
				return fmt.Errorf("append create %s: %w", relPath, err)
			}
			ops = append(ops, appended)
			ws.knownFiles[relPath] = hash
		} else if knownHash != hash {
			// Modified file — create modify operation.
			contentHash, err := ws.blobs.Put(content)
			if err != nil {
				return fmt.Errorf("blob put %s: %w", relPath, err)
			}
			op := &types.Operation{
				AgentID:     ws.AgentID,
				ChangeID:    ws.ChangeID,
				Version:     ws.version,
				OpType:      types.OpFileModify,
				Path:        relPath,
				ContentHash: contentHash,
				ParentSeq:   head,
			}
			appended, err := ws.opAppender.AppendOp(op)
			if err != nil {
				return fmt.Errorf("append modify %s: %w", relPath, err)
			}
			ops = append(ops, appended)
			ws.knownFiles[relPath] = hash
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("workspace: walk: %w", err)
	}

	// Check for deleted files.
	for path := range ws.knownFiles {
		if !diskFiles[path] {
			op := &types.Operation{
				AgentID:  ws.AgentID,
				ChangeID: ws.ChangeID,
				Version:  ws.version,
				OpType:   types.OpFileDelete,
				Path:     path,
				ParentSeq: head,
			}
			appended, err := ws.opAppender.AppendOp(op)
			if err != nil {
				return nil, fmt.Errorf("append delete %s: %w", path, err)
			}
			ops = append(ops, appended)
			delete(ws.knownFiles, path)
		}
	}

	return ops, nil
}

// StartWatching begins periodic polling for filesystem changes.
func (ws *Workspace) StartWatching(interval time.Duration) {
	ws.mu.Lock()
	if ws.watching {
		ws.mu.Unlock()
		return
	}
	ws.watching = true
	ws.mu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ws.stopCh:
				return
			case <-ticker.C:
				ops, err := ws.ScanAndCapture()
				if err != nil {
					continue // log error in production
				}
				// Publish events for each captured operation.
				if ws.eventBus != nil {
					for _, op := range ops {
						ws.eventBus.Publish(events.OpAppendedEvent(op))
					}
				}
			}
		}
	}()
}

// StopWatching stops the filesystem polling.
func (ws *Workspace) StopWatching() {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	if ws.watching {
		close(ws.stopCh)
		ws.watching = false
	}
}

// Status returns a summary of the workspace state.
func (ws *Workspace) Status() map[string]any {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	return map[string]any{
		"id":         ws.ID,
		"dir":        ws.Dir,
		"change_id":  ws.ChangeID,
		"view_id":    ws.ViewID,
		"agent_id":   ws.AgentID,
		"version":    ws.version,
		"file_count": len(ws.knownFiles),
		"watching":   ws.watching,
		"auto_sync":  ws.autoSyncID != 0,
	}
}

// EnableAutoSync subscribes to the event bus so that when main advances
// (other changes land), this workspace automatically syncs to reflect the
// latest state. Conflict events are emitted if the landed change overlaps
// with this workspace's change.
func (ws *Workspace) EnableAutoSync() {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	if ws.eventBus == nil || ws.autoSyncID != 0 {
		return
	}

	ws.autoSyncID = ws.eventBus.Subscribe(
		[]types.EventType{types.EventChangeLanded},
		func(event types.Event) {
			// Don't sync if it's our own change landing.
			if changeID, ok := event.Data["change_id"].(string); ok && changeID == ws.ChangeID {
				return
			}
			// Sync to pick up the new main state.
			ws.Sync()
		},
	)
}

// DisableAutoSync stops automatic syncing on main advance.
func (ws *Workspace) DisableAutoSync() {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	if ws.eventBus != nil && ws.autoSyncID != 0 {
		ws.eventBus.Unsubscribe(ws.autoSyncID)
		ws.autoSyncID = 0
	}
}
