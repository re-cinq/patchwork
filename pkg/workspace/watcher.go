package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/events"
	"github.com/re-cinq/patchwork/pkg/types"

	"github.com/fsnotify/fsnotify"
)

// Watcher monitors a workspace directory for filesystem changes using fsnotify.
// It debounces rapid changes and converts them to Patchwork operations.
type Watcher struct {
	ws       *Workspace
	watcher  *fsnotify.Watcher
	debounce time.Duration

	mu      sync.Mutex
	pending map[string]time.Time // path → last event time
	stopCh  chan struct{}
	running bool
}

// NewWatcher creates a filesystem watcher for the given workspace.
func NewWatcher(ws *Workspace, debounce time.Duration) (*Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	if debounce == 0 {
		debounce = 200 * time.Millisecond
	}

	return &Watcher{
		ws:       ws,
		watcher:  fw,
		debounce: debounce,
		pending:  make(map[string]time.Time),
		stopCh:   make(chan struct{}),
	}, nil
}

// Start begins watching the workspace directory.
func (w *Watcher) Start() error {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return nil
	}
	w.running = true
	w.mu.Unlock()

	// Add the workspace directory and all subdirectories.
	if err := w.addDirRecursive(w.ws.Dir); err != nil {
		return err
	}

	go w.eventLoop()
	go w.debounceLoop()

	return nil
}

// Stop halts filesystem watching.
func (w *Watcher) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.running {
		return nil
	}

	close(w.stopCh)
	w.running = false
	return w.watcher.Close()
}

func (w *Watcher) addDirRecursive(root string) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			name := info.Name()
			if strings.HasPrefix(name, ".") && path != root {
				return filepath.SkipDir
			}
			return w.watcher.Add(path)
		}
		return nil
	})
}

func (w *Watcher) eventLoop() {
	for {
		select {
		case <-w.stopCh:
			return
		case event, ok := <-w.watcher.Events:
			if !ok {
				return
			}
			w.handleEvent(event)
		case _, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			// In production, log errors.
		}
	}
}

func (w *Watcher) handleEvent(event fsnotify.Event) {
	// Skip hidden files and directories.
	relPath, err := filepath.Rel(w.ws.Dir, event.Name)
	if err != nil {
		return
	}
	if strings.HasPrefix(relPath, ".") || strings.Contains(relPath, "/.") {
		return
	}

	// Check if it's a directory event.
	if event.Has(fsnotify.Create) {
		info, err := os.Stat(event.Name)
		if err == nil && info.IsDir() {
			w.watcher.Add(event.Name)
			return
		}
	}

	// Record the event for debouncing.
	w.mu.Lock()
	w.pending[relPath] = time.Now()
	w.mu.Unlock()
}

func (w *Watcher) debounceLoop() {
	ticker := time.NewTicker(w.debounce)
	defer ticker.Stop()

	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.processPending()
		}
	}
}

func (w *Watcher) processPending() {
	w.mu.Lock()
	if len(w.pending) == 0 {
		w.mu.Unlock()
		return
	}

	now := time.Now()
	var ready []string
	for path, eventTime := range w.pending {
		if now.Sub(eventTime) >= w.debounce {
			ready = append(ready, path)
		}
	}

	for _, path := range ready {
		delete(w.pending, path)
	}
	w.mu.Unlock()

	if len(ready) == 0 {
		return
	}

	// Process each ready path.
	for _, relPath := range ready {
		w.processFileChange(relPath)
	}
}

func (w *Watcher) processFileChange(relPath string) {
	fullPath := filepath.Join(w.ws.Dir, relPath)

	w.ws.mu.Lock()
	defer w.ws.mu.Unlock()

	head, err := w.ws.opAppender.Head()
	if err != nil {
		return
	}

	info, err := os.Stat(fullPath)
	if os.IsNotExist(err) {
		// File was deleted.
		if _, known := w.ws.knownFiles[relPath]; known {
			op := &types.Operation{
				AgentID:   w.ws.AgentID,
				ChangeID:  w.ws.ChangeID,
				Version:   w.ws.version,
				OpType:    types.OpFileDelete,
				Path:      relPath,
				ParentSeq: head,
			}
			appended, err := w.ws.opAppender.AppendOp(op)
			if err == nil {
				delete(w.ws.knownFiles, relPath)
				if w.ws.eventBus != nil {
					w.ws.eventBus.PublishAsync(events.OpAppendedEvent(appended))
				}
			}
		}
		return
	}
	if err != nil || info.IsDir() {
		return
	}

	// Read the file.
	content, err := os.ReadFile(fullPath)
	if err != nil {
		return
	}

	h := sha256.Sum256(content)
	hash := hex.EncodeToString(h[:])

	knownHash, exists := w.ws.knownFiles[relPath]
	if exists && knownHash == hash {
		return // no change
	}

	contentHash, err := w.ws.blobs.Put(content)
	if err != nil {
		return
	}

	opType := types.OpFileCreate
	if exists {
		opType = types.OpFileModify
	}

	op := &types.Operation{
		AgentID:     w.ws.AgentID,
		ChangeID:    w.ws.ChangeID,
		Version:     w.ws.version,
		OpType:      opType,
		Path:        relPath,
		ContentHash: contentHash,
		ParentSeq:   head,
	}

	appended, err := w.ws.opAppender.AppendOp(op)
	if err == nil {
		w.ws.knownFiles[relPath] = hash
		if w.ws.eventBus != nil {
			w.ws.eventBus.PublishAsync(events.OpAppendedEvent(appended))
		}
	}
}
