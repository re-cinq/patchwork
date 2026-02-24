// Package server provides the core Patchwork server that ties all components together.
package server

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/blob"
	"github.com/re-cinq/patchwork/pkg/change"
	"github.com/re-cinq/patchwork/pkg/config"
	"github.com/re-cinq/patchwork/pkg/events"
	"github.com/re-cinq/patchwork/pkg/log"
	"github.com/re-cinq/patchwork/pkg/types"
	"github.com/re-cinq/patchwork/pkg/view"
	"github.com/re-cinq/patchwork/pkg/workspace"

	_ "github.com/mattn/go-sqlite3"
)

// Server is the core Patchwork server managing all subsystems.
type Server struct {
	Root    string
	OpLog   *log.OpLog
	Blobs   *blob.Store
	Changes *change.Store
	Views   *view.Engine
	Events  *events.Bus
	Config  *config.Store

	db         *sql.DB
	mu         sync.Mutex
	workspaces map[string]*workspace.Workspace

	// Submit queue (legacy inline, for backwards compat with tests)
	queue      []*types.QueueEntry
	queueMu    sync.Mutex

	// The real submit queue (nil until configured with SetupQueue)
	Queue *SubmitQueue

	// Auto-snapshot interval: create a snapshot every N landed operations.
	// 0 means disabled. Default: 100.
	SnapshotInterval uint64
	lastSnapshotSeq  uint64
}

// Init initializes a new Patchwork repository at the given root directory.
func Init(root string) (*Server, error) {
	pwDir := filepath.Join(root, ".patchwork")
	if err := os.MkdirAll(pwDir, 0o755); err != nil {
		return nil, fmt.Errorf("server: create .patchwork: %w", err)
	}

	return Open(root)
}

// Open opens an existing Patchwork repository.
func Open(root string) (*Server, error) {
	pwDir := filepath.Join(root, ".patchwork")

	// Open SQLite database.
	dbPath := filepath.Join(pwDir, "patchwork.db")
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("server: open db: %w", err)
	}

	// Initialize blob store.
	blobDir := filepath.Join(pwDir, "blobs")
	blobs, err := blob.NewStore(blobDir)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("server: init blobs: %w", err)
	}

	// Initialize operation log.
	opLog, err := log.Open(filepath.Join(pwDir, "oplog.db"))
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("server: init oplog: %w", err)
	}

	// Initialize change store.
	changes, err := change.NewStore(db)
	if err != nil {
		opLog.Close()
		db.Close()
		return nil, fmt.Errorf("server: init changes: %w", err)
	}

	// Initialize view engine.
	views, err := view.NewEngine(opLog, blobs, changes, db)
	if err != nil {
		opLog.Close()
		db.Close()
		return nil, fmt.Errorf("server: init views: %w", err)
	}

	// Initialize snapshots table.
	opLog.InitSnapshots()

	// Load persistent configuration.
	cfgStore, err := config.NewStore(pwDir)
	if err != nil {
		opLog.Close()
		db.Close()
		return nil, fmt.Errorf("server: init config: %w", err)
	}

	cfg := cfgStore.Get()
	snapshotInterval := uint64(100)
	if cfg.SnapshotInterval > 0 {
		snapshotInterval = cfg.SnapshotInterval
	}

	srv := &Server{
		Root:             root,
		OpLog:            opLog,
		Blobs:            blobs,
		Changes:          changes,
		Views:            views,
		Events:           events.NewBus(),
		Config:           cfgStore,
		db:               db,
		workspaces:       make(map[string]*workspace.Workspace),
		SnapshotInterval: snapshotInterval,
	}

	// If a test command was persisted, set up the queue.
	if cfg.TestCmd != "" {
		maxSpec := cfg.MaxSpeculative
		if maxSpec == 0 {
			maxSpec = 1
		}
		srv.SetupQueue(QueueConfig{
			TestCmd:        cfg.TestCmd,
			TestDir:        cfg.TestDir,
			MaxSpeculative: maxSpec,
		})
	}

	return srv, nil
}

// Close shuts down the server.
func (s *Server) Close() error {
	s.OpLog.Close()
	return s.db.Close()
}

// --- Operation Log ---

// ValidateOp checks an operation for correctness before appending.
func ValidateOp(op *types.Operation) error {
	if op.AgentID == "" {
		return fmt.Errorf("validate: agent_id is required")
	}
	if op.ChangeID == "" {
		return fmt.Errorf("validate: change_id is required")
	}
	if op.Path == "" {
		return fmt.Errorf("validate: path is required")
	}
	if op.OpType == "" {
		return fmt.Errorf("validate: op_type is required")
	}

	// Validate op_type is a known value.
	switch op.OpType {
	case types.OpFileCreate, types.OpFileModify, types.OpFileDelete, types.OpFileRename, types.OpFileCopy:
		// OK
	default:
		return fmt.Errorf("validate: unknown op_type: %q", op.OpType)
	}

	// Path validation: no absolute paths, no directory traversal.
	if strings.HasPrefix(op.Path, "/") {
		return fmt.Errorf("validate: path must be relative, got %q", op.Path)
	}
	if strings.Contains(op.Path, "..") {
		return fmt.Errorf("validate: path must not contain '..': %q", op.Path)
	}

	// Type-specific validation.
	switch op.OpType {
	case types.OpFileCreate:
		if op.ContentHash == "" {
			return fmt.Errorf("validate: content_hash is required for create operations")
		}
	case types.OpFileModify:
		if op.ContentHash == "" && op.DiffHash == "" {
			return fmt.Errorf("validate: content_hash or diff_hash is required for modify operations")
		}
	case types.OpFileRename:
		if op.OldPath == "" {
			return fmt.Errorf("validate: old_path is required for rename operations")
		}
		if strings.HasPrefix(op.OldPath, "/") || strings.Contains(op.OldPath, "..") {
			return fmt.Errorf("validate: old_path must be a safe relative path: %q", op.OldPath)
		}
	case types.OpFileCopy:
		if op.OldPath == "" {
			return fmt.Errorf("validate: old_path is required for copy operations")
		}
	}

	return nil
}

// AppendOp validates and appends an operation to the log and publishes an event.
func (s *Server) AppendOp(op *types.Operation) (*types.Operation, error) {
	if err := ValidateOp(op); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}

	// Verify the referenced change exists.
	_, err := s.Changes.Get(op.ChangeID)
	if err != nil {
		return nil, fmt.Errorf("server: change %q not found: %w", op.ChangeID, err)
	}

	// For creates, verify the blob exists.
	if op.OpType == types.OpFileCreate && op.ContentHash != "" {
		if _, err := s.Blobs.Get(op.ContentHash); err != nil {
			return nil, fmt.Errorf("server: blob %q not found for path %s: %w", op.ContentHash, op.Path, err)
		}
	}

	appended, err := s.OpLog.Append(op)
	if err != nil {
		return nil, err
	}
	s.Events.PublishAsync(events.OpAppendedEvent(appended))
	return appended, nil
}

// Head returns the current log head.
func (s *Server) Head() (uint64, error) {
	return s.OpLog.Head()
}

// --- Changes ---

// CreateChange creates a new change.
func (s *Server) CreateChange(id, title, author, target string, deps []string) (*types.Change, error) {
	if target == "" {
		target = "main"
	}
	return s.Changes.Create(id, title, author, target, deps)
}

// GetChange retrieves a change.
func (s *Server) GetChange(id string) (*types.Change, error) {
	return s.Changes.Get(id)
}

// ListChanges lists all changes with optional status filter.
func (s *Server) ListChanges(status *types.ChangeStatus) ([]*types.Change, error) {
	return s.Changes.List(status)
}

// AddVersion creates a new version of a change.
func (s *Server) AddVersion(changeID string, baseSeq uint64, message string, opSeqs []uint64) (*types.Version, error) {
	return s.Changes.AddVersion(changeID, baseSeq, message, opSeqs)
}

// UpdateChangeStatus updates the status of a change.
func (s *Server) UpdateChangeStatus(id string, status types.ChangeStatus) error {
	err := s.Changes.UpdateStatus(id, status)
	if err != nil {
		return err
	}
	if status == types.ChangeStatusLanded {
		ch, _ := s.Changes.Get(id)
		if ch != nil {
			s.Events.PublishAsync(events.ChangeLandedEvent(id, ch.CurrentVersion))
		}
		// Auto-snapshot if interval has elapsed.
		s.maybeSnapshot()
	}
	return nil
}

// maybeSnapshot creates a tree snapshot if enough operations have passed
// since the last snapshot. This accelerates future view materializations.
func (s *Server) maybeSnapshot() {
	if s.SnapshotInterval == 0 {
		return
	}

	head, err := s.OpLog.Head()
	if err != nil || head == 0 {
		return
	}

	if head-s.lastSnapshotSeq < s.SnapshotInterval {
		return
	}

	// Materialize the current main tree.
	v := &types.View{
		ID:             "__snapshot__",
		Owner:          "system",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyLastWrite,
	}
	ft, err := s.Views.MaterializeView(v)
	if err != nil {
		return
	}

	tree := make(map[string]string)
	for _, entry := range ft.Entries {
		tree[entry.Path] = entry.ContentHash
	}

	if _, err := s.OpLog.CreateSnapshot(head, tree); err == nil {
		s.lastSnapshotSeq = head
		// Keep only the 5 most recent snapshots.
		s.OpLog.PruneSnapshots(5)
	}
}

// --- Views ---

// CreateView creates a new view. If the view's overlays include changes with
// dependencies, those dependencies are automatically prepended as overlays
// (unless they're already landed or already included).
func (s *Server) CreateView(v *types.View) error {
	resolved, err := s.resolveDependencyOverlays(v.Overlays)
	if err != nil {
		return fmt.Errorf("server: resolve deps: %w", err)
	}
	v.Overlays = resolved
	return s.Views.CreateView(v)
}

// resolveDependencyOverlays prepends dependency overlays for any changes
// whose dependencies are not yet landed.
func (s *Server) resolveDependencyOverlays(overlays []types.Overlay) ([]types.Overlay, error) {
	included := make(map[string]bool)
	for _, o := range overlays {
		included[o.ChangeID] = true
	}

	var resolved []types.Overlay
	for _, o := range overlays {
		deps, err := s.Changes.GetDependencyChain(o.ChangeID)
		if err != nil {
			// If deps can't be resolved, just include the overlay as-is.
			continue
		}
		for _, dep := range deps {
			if included[dep.ID] || dep.Status == types.ChangeStatusLanded {
				continue
			}
			// Auto-include dependency as an overlay.
			resolved = append(resolved, types.Overlay{
				ChangeID: dep.ID,
				Version:  dep.CurrentVersion,
			})
			included[dep.ID] = true
		}
	}

	// Append original overlays after dependencies.
	resolved = append(resolved, overlays...)
	return resolved, nil
}

// GetView retrieves a view.
func (s *Server) GetView(id string) (*types.View, error) {
	return s.Views.GetView(id)
}

// MaterializeView materializes a view into a file tree.
func (s *Server) MaterializeView(viewID string) (*types.FileTree, error) {
	return s.Views.Materialize(viewID)
}

// ReadFile reads a file from a view.
func (s *Server) ReadFile(viewID, path string) ([]byte, error) {
	return s.Views.ReadFile(viewID, path)
}

// --- Workspaces ---

// CreateWorkspace creates a new workspace synced with a view.
func (s *Server) CreateWorkspace(id, changeID, agentID, dir string) (*workspace.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Create a view for this workspace.
	viewID := "view-" + id
	ch, err := s.Changes.Get(changeID)
	if err != nil {
		return nil, fmt.Errorf("server: change not found: %w", err)
	}

	v := &types.View{
		ID:    viewID,
		Owner: agentID,
		Base: types.ViewBase{
			Type: types.ViewBaseMainAtLatest,
		},
		Overlays: []types.Overlay{
			{
				ChangeID: changeID,
				Version:  ch.CurrentVersion,
			},
		},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	if err := s.Views.CreateView(v); err != nil {
		return nil, fmt.Errorf("server: create view: %w", err)
	}

	ws, err := workspace.New(workspace.Config{
		ID:         id,
		Dir:        dir,
		ChangeID:   changeID,
		ViewID:     viewID,
		AgentID:    agentID,
		Version:    ch.CurrentVersion,
		OpAppender: s,
		ViewReader: s.Views,
		Blobs:      s.Blobs,
		EventBus:   s.Events,
	})
	if err != nil {
		return nil, fmt.Errorf("server: create workspace: %w", err)
	}

	// Perform initial sync so the workspace directory is populated.
	if err := ws.Sync(); err != nil {
		return nil, fmt.Errorf("server: initial sync: %w", err)
	}

	s.workspaces[id] = ws
	return ws, nil
}

// GetWorkspace retrieves a workspace by ID.
func (s *Server) GetWorkspace(id string) (*workspace.Workspace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.workspaces[id]
	return ws, ok
}

// ListWorkspaces returns all active workspaces.
func (s *Server) ListWorkspaces() []*workspace.Workspace {
	s.mu.Lock()
	defer s.mu.Unlock()

	var result []*workspace.Workspace
	for _, ws := range s.workspaces {
		result = append(result, ws)
	}
	return result
}

// DestroyWorkspace stops and removes a workspace.
func (s *Server) DestroyWorkspace(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[id]
	if !ok {
		return fmt.Errorf("server: workspace not found: %s", id)
	}

	ws.StopWatching()
	delete(s.workspaces, id)

	// Clean up the view.
	viewID := "view-" + id
	s.Views.DeleteView(viewID)

	return nil
}

// --- Submit Queue ---

// SetupQueue configures and returns the submit queue.
// It also persists the queue configuration so it survives restarts.
func (s *Server) SetupQueue(cfg QueueConfig) *SubmitQueue {
	s.Queue = NewSubmitQueue(s, cfg)

	// Persist queue config.
	if s.Config != nil {
		s.Config.Update(func(c *config.Config) {
			c.TestCmd = cfg.TestCmd
			c.TestDir = cfg.TestDir
			c.MaxSpeculative = cfg.MaxSpeculative
		})
	}

	return s.Queue
}

// Submit adds a change to the submit queue.
func (s *Server) Submit(changeID string) (*types.QueueEntry, error) {
	// Use the real queue if configured.
	if s.Queue != nil {
		return s.Queue.Enqueue(changeID)
	}

	// Fallback inline queue for simple usage.
	ch, err := s.Changes.Get(changeID)
	if err != nil {
		return nil, err
	}

	if ch.Status != types.ChangeStatusReady && ch.Status != types.ChangeStatusDraft {
		return nil, fmt.Errorf("server: change %s is in status %s, cannot submit", changeID, ch.Status)
	}

	if err := s.Changes.UpdateStatus(changeID, types.ChangeStatusTesting); err != nil {
		return nil, err
	}

	entry := &types.QueueEntry{
		ChangeID:   changeID,
		Version:    ch.CurrentVersion,
		EnteredAt:  time.Now().UTC(),
		TestStatus: types.TestStatusPending,
	}

	s.queueMu.Lock()
	entry.Position = len(s.queue)
	s.queue = append(s.queue, entry)
	s.queueMu.Unlock()

	return entry, nil
}

// GetQueueStatus returns the current state of the submit queue.
func (s *Server) GetQueueStatus() []*types.QueueEntry {
	if s.Queue != nil {
		return s.Queue.Status()
	}

	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	result := make([]*types.QueueEntry, len(s.queue))
	copy(result, s.queue)
	return result
}

// LandChange directly lands a change (bypassing the queue, for testing).
func (s *Server) LandChange(changeID string) error {
	return s.UpdateChangeStatus(changeID, types.ChangeStatusLanded)
}

// Status returns a summary of the server state.
func (s *Server) Status() map[string]any {
	head, _ := s.OpLog.Head()
	changes, _ := s.Changes.List(nil)
	views, _ := s.Views.ListViews("")

	s.queueMu.Lock()
	queueLen := len(s.queue)
	s.queueMu.Unlock()

	s.mu.Lock()
	wsCount := len(s.workspaces)
	s.mu.Unlock()

	return map[string]any{
		"root":        s.Root,
		"head":        head,
		"changes":     len(changes),
		"views":       len(views),
		"workspaces":  wsCount,
		"queue_depth": queueLen,
	}
}
