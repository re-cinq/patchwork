// Package view materializes file trees from the operation log.
package view

import (
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/blob"
	"github.com/re-cinq/patchwork/pkg/change"
	"github.com/re-cinq/patchwork/pkg/diff"
	"github.com/re-cinq/patchwork/pkg/log"
	"github.com/re-cinq/patchwork/pkg/types"
)

// Engine materializes views into file trees and manages caching.
type Engine struct {
	oplog    *log.OpLog
	blobs    *blob.Store
	changes  *change.Store
	db       *sql.DB
	cache    *Cache
	mu       sync.RWMutex
}

// NewEngine creates a new view engine.
func NewEngine(oplog *log.OpLog, blobs *blob.Store, changes *change.Store, db *sql.DB) (*Engine, error) {
	if err := migrate(db); err != nil {
		return nil, fmt.Errorf("view: migrate: %w", err)
	}
	return &Engine{
		oplog:   oplog,
		blobs:   blobs,
		changes: changes,
		db:      db,
		cache:   NewCache(db),
	}, nil
}

func migrate(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS views (
			id              TEXT PRIMARY KEY,
			owner           TEXT NOT NULL,
			base_type       TEXT NOT NULL DEFAULT 'main_at_latest',
			base_seq        INTEGER NOT NULL DEFAULT 0,
			conflict_policy TEXT NOT NULL DEFAULT 'warn',
			created_at      TEXT NOT NULL,
			updated_at      TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS view_overlays (
			view_id   TEXT NOT NULL,
			change_id TEXT NOT NULL,
			version   INTEGER NOT NULL,
			pin       INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL,
			PRIMARY KEY (view_id, change_id),
			FOREIGN KEY (view_id) REFERENCES views(id)
		);

		CREATE TABLE IF NOT EXISTS view_cache (
			view_id      TEXT NOT NULL,
			path         TEXT NOT NULL,
			seq          INTEGER NOT NULL,
			content_hash TEXT NOT NULL,
			PRIMARY KEY (view_id, path)
		);
	`)
	return err
}

// CreateView persists a new view definition.
func (e *Engine) CreateView(v *types.View) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UTC()
	tx, err := e.db.Begin()
	if err != nil {
		return fmt.Errorf("view: begin tx: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO views (id, owner, base_type, base_seq, conflict_policy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Owner, string(v.Base.Type), v.Base.Seq,
		string(v.ConflictPolicy), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("view: insert: %w", err)
	}

	for i, overlay := range v.Overlays {
		pin := 0
		if overlay.Pin {
			pin = 1
		}
		_, err = tx.Exec(`
			INSERT INTO view_overlays (view_id, change_id, version, pin, sort_order)
			VALUES (?, ?, ?, ?, ?)`,
			v.ID, overlay.ChangeID, overlay.Version, pin, i,
		)
		if err != nil {
			return fmt.Errorf("view: insert overlay: %w", err)
		}
	}

	return tx.Commit()
}

// GetView retrieves a view definition.
func (e *Engine) GetView(id string) (*types.View, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	return e.getView(id)
}

func (e *Engine) getView(id string) (*types.View, error) {
	var v types.View
	var createdAt, updatedAt string

	err := e.db.QueryRow(`
		SELECT id, owner, base_type, base_seq, conflict_policy, created_at, updated_at
		FROM views WHERE id = ?`, id).Scan(
		&v.ID, &v.Owner, &v.Base.Type, &v.Base.Seq,
		&v.ConflictPolicy, &createdAt, &updatedAt,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("view: not found: %s", id)
		}
		return nil, fmt.Errorf("view: get: %w", err)
	}

	rows, err := e.db.Query(`
		SELECT change_id, version, pin FROM view_overlays
		WHERE view_id = ? ORDER BY sort_order`, id)
	if err != nil {
		return nil, fmt.Errorf("view: get overlays: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var o types.Overlay
		var pin int
		if err := rows.Scan(&o.ChangeID, &o.Version, &pin); err != nil {
			return nil, fmt.Errorf("view: scan overlay: %w", err)
		}
		o.Pin = pin != 0
		v.Overlays = append(v.Overlays, o)
	}

	return &v, rows.Err()
}

// DeleteView removes a view and its cache.
func (e *Engine) DeleteView(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	tx, err := e.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	tx.Exec(`DELETE FROM view_cache WHERE view_id = ?`, id)
	tx.Exec(`DELETE FROM view_overlays WHERE view_id = ?`, id)
	_, err = tx.Exec(`DELETE FROM views WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// AddOverlay adds or updates an overlay on a view.
func (e *Engine) AddOverlay(viewID string, overlay types.Overlay) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Get current max sort_order.
	var maxOrder int
	e.db.QueryRow(`SELECT COALESCE(MAX(sort_order), -1) FROM view_overlays WHERE view_id = ?`, viewID).Scan(&maxOrder)

	pin := 0
	if overlay.Pin {
		pin = 1
	}
	_, err := e.db.Exec(`
		INSERT OR REPLACE INTO view_overlays (view_id, change_id, version, pin, sort_order)
		VALUES (?, ?, ?, ?, ?)`,
		viewID, overlay.ChangeID, overlay.Version, pin, maxOrder+1,
	)
	if err != nil {
		return fmt.Errorf("view: add overlay: %w", err)
	}

	// Invalidate cache for this view.
	e.db.Exec(`DELETE FROM view_cache WHERE view_id = ?`, viewID)
	return nil
}

// RemoveOverlay removes an overlay from a view.
func (e *Engine) RemoveOverlay(viewID, changeID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	_, err := e.db.Exec(`DELETE FROM view_overlays WHERE view_id = ? AND change_id = ?`, viewID, changeID)
	if err != nil {
		return fmt.Errorf("view: remove overlay: %w", err)
	}
	e.db.Exec(`DELETE FROM view_cache WHERE view_id = ?`, viewID)
	return nil
}

// Materialize produces a file tree from a persisted view, using the cache when possible.
func (e *Engine) Materialize(viewID string) (*types.FileTree, error) {
	e.mu.RLock()
	v, err := e.getView(viewID)
	e.mu.RUnlock()
	if err != nil {
		return nil, err
	}

	// Try cache-accelerated materialization for persisted views.
	ft, err := e.materializeWithCache(viewID, v)
	if err != nil {
		return nil, err
	}

	// Populate the cache with results.
	for _, entry := range ft.Entries {
		if !entry.IsConflict {
			e.cache.Put(viewID, entry.Path, entry.ContentHash, ft.Seq)
		}
	}

	return ft, nil
}

// materializeWithCache attempts to use cached tree state to avoid full replay.
func (e *Engine) materializeWithCache(viewID string, v *types.View) (*types.FileTree, error) {
	// Only use cache for base-only views (no overlays) to keep correctness simple.
	// Overlay materialization always does full replay since overlay ops can change.
	if len(v.Overlays) > 0 {
		return e.MaterializeView(v)
	}

	// Check if we have a cached tree for this view.
	cachedTree, cachedSeq, err := e.cache.GetTree(viewID)
	if err != nil || len(cachedTree) == 0 {
		return e.MaterializeView(v)
	}

	// Get current head.
	head, err := e.oplog.Head()
	if err != nil {
		return e.MaterializeView(v)
	}

	baseSeq := v.Base.Seq
	if v.Base.Type == types.ViewBaseMainAtLatest {
		baseSeq = head
	}

	// If cache is current, return it directly.
	if cachedSeq >= baseSeq {
		ft := &types.FileTree{ViewID: viewID, Seq: baseSeq}
		for path, hash := range cachedTree {
			ft.Entries = append(ft.Entries, types.FileEntry{
				Path:        path,
				ContentHash: hash,
			})
		}
		return ft, nil
	}

	// Cache is stale — replay only the new operations since cachedSeq.
	tree := make(map[string]string)
	for k, v := range cachedTree {
		tree[k] = v
	}

	newOps, err := e.oplog.GetRange(cachedSeq+1, baseSeq)
	if err != nil {
		// Fallback to full materialization.
		return e.MaterializeView(v)
	}

	for _, op := range newOps {
		ch, err := e.changes.Get(op.ChangeID)
		if err != nil {
			continue
		}
		if ch.Status != types.ChangeStatusLanded {
			continue
		}
		applyOp(tree, op, e.blobs)
	}

	ft := &types.FileTree{ViewID: viewID, Seq: baseSeq}
	for path, hash := range tree {
		ft.Entries = append(ft.Entries, types.FileEntry{
			Path:        path,
			ContentHash: hash,
		})
	}

	// Update the cache with the new state.
	e.cache.InvalidateView(viewID)
	for path, hash := range tree {
		e.cache.Put(viewID, path, hash, baseSeq)
	}

	return ft, nil
}

// MaterializeView produces a file tree from a view definition (doesn't need to be persisted).
func (e *Engine) MaterializeView(v *types.View) (*types.FileTree, error) {
	// Determine the base sequence.
	baseSeq := v.Base.Seq
	if v.Base.Type == types.ViewBaseMainAtLatest {
		head, err := e.oplog.Head()
		if err != nil {
			return nil, fmt.Errorf("view: get head: %w", err)
		}
		baseSeq = head
	}

	// Step 1: Build base tree from landed operations.
	// Try to start from a snapshot to avoid replaying the entire log.
	tree := make(map[string]string) // path → content_hash
	startSeq := uint64(1)

	if baseSeq > 0 {
		snap, err := e.oplog.GetLatestSnapshot(baseSeq)
		if err == nil && snap != nil {
			// Start from the snapshot.
			for k, v := range snap.Tree {
				tree[k] = v
			}
			startSeq = snap.Seq + 1
		}

		if startSeq <= baseSeq {
			ops, err := e.oplog.GetRange(startSeq, baseSeq)
			if err != nil {
				return nil, fmt.Errorf("view: get base ops: %w", err)
			}
			for _, op := range ops {
				// Only include operations from landed changes.
				ch, err := e.changes.Get(op.ChangeID)
				if err != nil {
					continue // skip if change not found
				}
				if ch.Status != types.ChangeStatusLanded {
					continue
				}
				applyOp(tree, op, e.blobs)
			}
		}
	}

	// Step 2: Layer on overlays.
	var conflicts []types.ConflictEvent
	for _, overlay := range v.Overlays {
		ops, err := e.oplog.GetByChange(overlay.ChangeID, overlay.Version)
		if err != nil {
			return nil, fmt.Errorf("view: get overlay ops for %s v%d: %w", overlay.ChangeID, overlay.Version, err)
		}
		for _, op := range ops {
			if op.OpType == types.OpFileModify {
				if existing, ok := tree[op.Path]; ok {
					conflict := detectConflict(op, existing, overlay.ChangeID, overlay.Version, e.blobs)
					if conflict != nil {
						if conflict.Type == "clean_merge" && conflict.ConflictMarkers != "" {
							// Clean merge — use the merged content.
							tree[op.Path] = conflict.ConflictMarkers
							continue
						}
						switch v.ConflictPolicy {
						case types.ConflictPolicyWarn:
							conflicts = append(conflicts, *conflict)
							if conflict.ConflictMarkers != "" {
								// Store content with conflict markers.
								tree[op.Path] = conflict.ConflictMarkers
								continue
							}
						case types.ConflictPolicyLastWrite:
							// Fall through to applyOp.
						case types.ConflictPolicyManual:
							return nil, fmt.Errorf("view: conflict on %s requires manual resolution", op.Path)
						}
					}
				}
			}
			applyOp(tree, op, e.blobs)
		}
	}

	// Build the file tree.
	ft := &types.FileTree{
		ViewID: v.ID,
		Seq:    baseSeq,
	}
	for path, hash := range tree {
		entry := types.FileEntry{
			Path:        path,
			ContentHash: hash,
		}
		// Attach conflict info if applicable.
		for _, c := range conflicts {
			if c.Path == path {
				entry.IsConflict = true
				cc := c
				entry.ConflictInfo = &cc
				break
			}
		}
		ft.Entries = append(ft.Entries, entry)
	}

	return ft, nil
}

// ReadFile reads a single file from a materialized view.
func (e *Engine) ReadFile(viewID, path string) ([]byte, error) {
	ft, err := e.Materialize(viewID)
	if err != nil {
		return nil, err
	}

	for _, entry := range ft.Entries {
		if entry.Path == path {
			return e.blobs.Get(entry.ContentHash)
		}
	}
	return nil, fmt.Errorf("view: file not found: %s", path)
}

// InvalidateCache clears the cache for a view, or for a specific path within a view.
func (e *Engine) InvalidateCache(viewID string, path string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if path == "" {
		e.db.Exec(`DELETE FROM view_cache WHERE view_id = ?`, viewID)
	} else {
		e.db.Exec(`DELETE FROM view_cache WHERE view_id = ? AND path = ?`, viewID, path)
	}
}

// ListViews returns all views, optionally filtered by owner.
func (e *Engine) ListViews(owner string) ([]*types.View, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	query := `SELECT id FROM views`
	var args []any
	if owner != "" {
		query += ` WHERE owner = ?`
		args = append(args, owner)
	}
	query += ` ORDER BY created_at DESC`

	rows, err := e.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("view: list: %w", err)
	}
	defer rows.Close()

	var views []*types.View
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		v, err := e.getView(id)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, rows.Err()
}

func applyOp(tree map[string]string, op *types.Operation, blobs *blob.Store) {
	switch op.OpType {
	case types.OpFileCreate:
		tree[op.Path] = op.ContentHash
	case types.OpFileModify:
		if op.ContentHash != "" {
			// Full content replacement.
			tree[op.Path] = op.ContentHash
		} else if op.DiffHash != "" {
			// Apply diff — for now we store result hash in the diff blob.
			diffData, err := blobs.Get(op.DiffHash)
			if err == nil {
				// The diff blob contains the result content directly for simplicity.
				resultHash, err := blobs.Put(diffData)
				if err == nil {
					tree[op.Path] = resultHash
				}
			}
		}
	case types.OpFileDelete:
		delete(tree, op.Path)
	case types.OpFileRename:
		if hash, ok := tree[op.OldPath]; ok {
			tree[op.Path] = hash
			delete(tree, op.OldPath)
		}
	case types.OpFileCopy:
		if hash, ok := tree[op.OldPath]; ok {
			tree[op.Path] = hash
		}
	}
}

// detectConflict performs a 3-way merge to detect conflicts between the
// current tree content and an overlay's modification.
//
// The three inputs for the merge:
//   - base: the content the overlay was originally based on (from op.Metadata["base_hash"])
//   - ours: the current tree content (what's landed)
//   - theirs: the overlay's new content
//
// If no base hash is available, we fall back to comparing content hashes directly.
func detectConflict(op *types.Operation, existingHash, changeID string, version uint32, blobs *blob.Store) *types.ConflictEvent {
	// Get the overlay's new content.
	theirHash := op.ContentHash
	if theirHash == "" && op.DiffHash != "" {
		theirHash = op.DiffHash // fallback
	}
	if theirHash == "" {
		return nil
	}

	// If existing content matches the overlay's result, no conflict.
	if existingHash == theirHash {
		return nil
	}

	// Try to get base content from metadata.
	var baseHash string
	if op.Metadata != nil {
		if bh, ok := op.Metadata["base_hash"].(string); ok {
			baseHash = bh
		}
	}

	// If we have all three versions, do a real 3-way merge.
	if baseHash != "" {
		baseContent, err := blobs.Get(baseHash)
		if err != nil {
			goto simpleConflict
		}
		oursContent, err := blobs.Get(existingHash)
		if err != nil {
			goto simpleConflict
		}
		theirsContent, err := blobs.Get(theirHash)
		if err != nil {
			goto simpleConflict
		}

		result := diff.Merge3(
			string(baseContent),
			string(oursContent),
			string(theirsContent),
			"landed",
			changeID,
		)

		if result.Clean {
			// Clean merge — store the merged content and update the tree.
			mergedHash, err := blobs.Put([]byte(result.Content))
			if err == nil {
				// Return a "clean merge" event — no conflict markers needed.
				return &types.ConflictEvent{
					Type:         "clean_merge",
					Path:         op.Path,
					YourChange:   changeID,
					YourVersion:  version,
					BaseContent:  baseHash,
					YourContent:  theirHash,
					TheirContent: existingHash,
					ConflictMarkers: mergedHash,
				}
			}
		}

		// Conflict — store the merged content with markers.
		mergedHash, _ := blobs.Put([]byte(result.Content))
		return &types.ConflictEvent{
			Type:            "file_conflict",
			Path:            op.Path,
			YourChange:      changeID,
			YourVersion:     version,
			ConflictingOp:   0,
			BaseContent:     baseHash,
			YourContent:     theirHash,
			TheirContent:    existingHash,
			ConflictMarkers: mergedHash,
		}
	}

simpleConflict:
	// Without a base, we can only detect that the contents differ.
	// If both sides modified the same file, that's a potential conflict.
	if existingHash != theirHash {
		return &types.ConflictEvent{
			Type:         "file_conflict",
			Path:         op.Path,
			YourChange:   changeID,
			YourVersion:  version,
			YourContent:  theirHash,
			TheirContent: existingHash,
		}
	}

	return nil
}
