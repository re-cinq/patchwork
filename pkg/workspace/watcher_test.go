package workspace

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/re-cinq/patchwork/pkg/blob"
	"github.com/re-cinq/patchwork/pkg/events"
	"github.com/re-cinq/patchwork/pkg/types"
)

// mockAppender records operations for testing.
type mockAppender struct {
	mu   sync.Mutex
	ops  []*types.Operation
	head uint64
}

func (m *mockAppender) AppendOp(op *types.Operation) (*types.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.head++
	out := *op
	out.ID = m.head
	m.ops = append(m.ops, &out)
	return &out, nil
}

func (m *mockAppender) Head() (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.head, nil
}

func (m *mockAppender) getOps() []*types.Operation {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]*types.Operation, len(m.ops))
	copy(result, m.ops)
	return result
}

// mockViewer returns an empty tree (no initial files).
type mockViewer struct{}

func (m *mockViewer) ReadFile(viewID, path string) ([]byte, error) {
	return nil, os.ErrNotExist
}

func (m *mockViewer) Materialize(viewID string) (*types.FileTree, error) {
	return &types.FileTree{ViewID: viewID}, nil
}

func TestWatcherDetectsNewFile(t *testing.T) {
	dir := t.TempDir()
	blobs, _ := blob.NewStore(filepath.Join(dir, "blobs"))
	appender := &mockAppender{}
	bus := events.NewBus()

	ws, err := New(Config{
		ID:         "ws-1",
		Dir:        filepath.Join(dir, "workspace"),
		ChangeID:   "ch-1",
		ViewID:     "v-1",
		AgentID:    "agent-1",
		Version:    1,
		OpAppender: appender,
		ViewReader: &mockViewer{},
		Blobs:      blobs,
		EventBus:   bus,
	})
	if err != nil {
		t.Fatal(err)
	}

	watcher, err := NewWatcher(ws, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()

	// Create a file.
	os.WriteFile(filepath.Join(dir, "workspace", "test.go"), []byte("package test\n"), 0o644)

	// Wait for fsnotify + debounce.
	time.Sleep(500 * time.Millisecond)

	ops := appender.getOps()
	if len(ops) == 0 {
		t.Fatal("expected at least one operation from watcher")
	}

	found := false
	for _, op := range ops {
		if op.Path == "test.go" && op.OpType == types.OpFileCreate {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected create operation for test.go, got: %+v", ops)
	}
}

func TestWatcherDetectsModification(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "workspace")
	blobs, _ := blob.NewStore(filepath.Join(dir, "blobs"))
	appender := &mockAppender{}

	// Pre-create a file.
	os.MkdirAll(wsDir, 0o755)
	os.WriteFile(filepath.Join(wsDir, "existing.go"), []byte("original\n"), 0o644)

	ws, err := New(Config{
		ID:         "ws-1",
		Dir:        wsDir,
		ChangeID:   "ch-1",
		ViewID:     "v-1",
		AgentID:    "agent-1",
		Version:    1,
		OpAppender: appender,
		ViewReader: &mockViewer{},
		Blobs:      blobs,
		EventBus:   events.NewBus(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Register the file as known.
	ws.mu.Lock()
	ws.knownFiles["existing.go"] = blob.Hash([]byte("original\n"))
	ws.mu.Unlock()

	watcher, err := NewWatcher(ws, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()

	// Modify the file.
	os.WriteFile(filepath.Join(wsDir, "existing.go"), []byte("modified\n"), 0o644)

	time.Sleep(500 * time.Millisecond)

	ops := appender.getOps()
	found := false
	for _, op := range ops {
		if op.Path == "existing.go" && op.OpType == types.OpFileModify {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected modify operation for existing.go")
	}
}

func TestWatcherDetectsDeletion(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "workspace")
	blobs, _ := blob.NewStore(filepath.Join(dir, "blobs"))
	appender := &mockAppender{}

	os.MkdirAll(wsDir, 0o755)
	os.WriteFile(filepath.Join(wsDir, "delete-me.go"), []byte("bye\n"), 0o644)

	ws, err := New(Config{
		ID:         "ws-1",
		Dir:        wsDir,
		ChangeID:   "ch-1",
		ViewID:     "v-1",
		AgentID:    "agent-1",
		Version:    1,
		OpAppender: appender,
		ViewReader: &mockViewer{},
		Blobs:      blobs,
		EventBus:   events.NewBus(),
	})
	if err != nil {
		t.Fatal(err)
	}

	ws.mu.Lock()
	ws.knownFiles["delete-me.go"] = blob.Hash([]byte("bye\n"))
	ws.mu.Unlock()

	watcher, err := NewWatcher(ws, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()

	// Delete the file.
	os.Remove(filepath.Join(wsDir, "delete-me.go"))

	time.Sleep(500 * time.Millisecond)

	ops := appender.getOps()
	found := false
	for _, op := range ops {
		if op.Path == "delete-me.go" && op.OpType == types.OpFileDelete {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected delete operation for delete-me.go")
	}
}

func TestWatcherIgnoresHiddenFiles(t *testing.T) {
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "workspace")
	blobs, _ := blob.NewStore(filepath.Join(dir, "blobs"))
	appender := &mockAppender{}

	os.MkdirAll(wsDir, 0o755)

	ws, err := New(Config{
		ID:         "ws-1",
		Dir:        wsDir,
		ChangeID:   "ch-1",
		ViewID:     "v-1",
		AgentID:    "agent-1",
		Version:    1,
		OpAppender: appender,
		ViewReader: &mockViewer{},
		Blobs:      blobs,
		EventBus:   events.NewBus(),
	})
	if err != nil {
		t.Fatal(err)
	}

	watcher, err := NewWatcher(ws, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()

	// Create hidden files — should be ignored.
	os.WriteFile(filepath.Join(wsDir, ".hidden"), []byte("secret\n"), 0o644)
	os.MkdirAll(filepath.Join(wsDir, ".git"), 0o755)
	os.WriteFile(filepath.Join(wsDir, ".git", "config"), []byte("[core]\n"), 0o644)

	// Create a visible file.
	os.WriteFile(filepath.Join(wsDir, "visible.go"), []byte("package visible\n"), 0o644)

	time.Sleep(500 * time.Millisecond)

	ops := appender.getOps()
	for _, op := range ops {
		if op.Path == ".hidden" || op.Path == ".git/config" {
			t.Fatalf("hidden file should not generate operation: %s", op.Path)
		}
	}
}
