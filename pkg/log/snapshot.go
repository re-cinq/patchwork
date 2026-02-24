package log

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// Snapshot represents a point-in-time capture of the full file tree state.
// Like Git packfiles, snapshots allow materialization to start from a known
// state rather than replaying the entire operation log from the beginning.
type Snapshot struct {
	ID        uint64            `json:"id"`
	Seq       uint64            `json:"seq"`        // the operation log sequence this snapshot is valid through
	Tree      map[string]string `json:"tree"`       // path → content_hash
	CreatedAt time.Time         `json:"created_at"`
}

// InitSnapshots creates the snapshots table if needed.
func (l *OpLog) InitSnapshots() error {
	_, err := l.db.Exec(`
		CREATE TABLE IF NOT EXISTS snapshots (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			seq        INTEGER NOT NULL UNIQUE,
			tree       TEXT NOT NULL,
			created_at TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_snapshots_seq ON snapshots(seq DESC);
	`)
	return err
}

// CreateSnapshot saves a tree state at the given sequence.
func (l *OpLog) CreateSnapshot(seq uint64, tree map[string]string) (*Snapshot, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	treeJSON, err := json.Marshal(tree)
	if err != nil {
		return nil, fmt.Errorf("snapshot: marshal tree: %w", err)
	}

	now := time.Now().UTC()
	result, err := l.db.Exec(`
		INSERT OR REPLACE INTO snapshots (seq, tree, created_at)
		VALUES (?, ?, ?)`,
		seq, string(treeJSON), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, fmt.Errorf("snapshot: insert: %w", err)
	}

	id, _ := result.LastInsertId()
	return &Snapshot{
		ID:        uint64(id),
		Seq:       seq,
		Tree:      tree,
		CreatedAt: now,
	}, nil
}

// GetLatestSnapshot returns the most recent snapshot at or before the given sequence.
func (l *OpLog) GetLatestSnapshot(beforeSeq uint64) (*Snapshot, error) {
	var s Snapshot
	var treeJSON, createdStr string

	err := l.db.QueryRow(`
		SELECT id, seq, tree, created_at FROM snapshots
		WHERE seq <= ? ORDER BY seq DESC LIMIT 1`,
		beforeSeq,
	).Scan(&s.ID, &s.Seq, &treeJSON, &createdStr)

	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // no snapshot available
		}
		return nil, fmt.Errorf("snapshot: get latest: %w", err)
	}

	if err := json.Unmarshal([]byte(treeJSON), &s.Tree); err != nil {
		return nil, fmt.Errorf("snapshot: unmarshal tree: %w", err)
	}
	s.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)

	return &s, nil
}

// ListSnapshots returns all snapshots ordered by sequence.
func (l *OpLog) ListSnapshots() ([]*Snapshot, error) {
	rows, err := l.db.Query(`SELECT id, seq, created_at FROM snapshots ORDER BY seq DESC`)
	if err != nil {
		return nil, fmt.Errorf("snapshot: list: %w", err)
	}
	defer rows.Close()

	var snapshots []*Snapshot
	for rows.Next() {
		var s Snapshot
		var createdStr string
		if err := rows.Scan(&s.ID, &s.Seq, &createdStr); err != nil {
			return nil, fmt.Errorf("snapshot: scan: %w", err)
		}
		s.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
		snapshots = append(snapshots, &s)
	}

	return snapshots, rows.Err()
}

// DeleteSnapshot removes a snapshot.
func (l *OpLog) DeleteSnapshot(id uint64) error {
	_, err := l.db.Exec(`DELETE FROM snapshots WHERE id = ?`, id)
	return err
}

// PruneSnapshots keeps only the N most recent snapshots.
func (l *OpLog) PruneSnapshots(keep int) (int, error) {
	result, err := l.db.Exec(`
		DELETE FROM snapshots WHERE id NOT IN (
			SELECT id FROM snapshots ORDER BY seq DESC LIMIT ?
		)`, keep)
	if err != nil {
		return 0, fmt.Errorf("snapshot: prune: %w", err)
	}
	n, _ := result.RowsAffected()
	return int(n), nil
}
