// Package change manages the lifecycle of changes and their versions.
package change

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"
)

// Store manages changes and their versions in SQLite.
type Store struct {
	db *sql.DB
	mu sync.RWMutex
}

// NewStore creates a change store using the given SQLite database.
func NewStore(db *sql.DB) (*Store, error) {
	if err := migrate(db); err != nil {
		return nil, fmt.Errorf("change: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

func migrate(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS changes (
			id          TEXT PRIMARY KEY,
			title       TEXT NOT NULL,
			author      TEXT NOT NULL,
			target      TEXT NOT NULL DEFAULT 'main',
			status      TEXT NOT NULL DEFAULT 'draft',
			current_ver INTEGER NOT NULL DEFAULT 1,
			deps        TEXT,
			metadata    TEXT,
			created_at  TEXT NOT NULL,
			updated_at  TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS change_versions (
			change_id   TEXT NOT NULL,
			version     INTEGER NOT NULL,
			base_seq    INTEGER NOT NULL,
			message     TEXT,
			created_at  TEXT NOT NULL,
			test_status TEXT,
			test_output TEXT,
			PRIMARY KEY (change_id, version),
			FOREIGN KEY (change_id) REFERENCES changes(id)
		);

		CREATE TABLE IF NOT EXISTS version_operations (
			change_id TEXT NOT NULL,
			version   INTEGER NOT NULL,
			op_seq    INTEGER NOT NULL,
			PRIMARY KEY (change_id, version, op_seq),
			FOREIGN KEY (change_id, version) REFERENCES change_versions(change_id, version)
		);
	`)
	return err
}

// Create creates a new change in Draft status.
func (s *Store) Create(id, title, author, target string, deps []string) (*types.Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	depsJSON, _ := json.Marshal(deps)
	metaJSON, _ := json.Marshal(map[string]any{})

	_, err := s.db.Exec(`
		INSERT INTO changes (id, title, author, target, status, current_ver, deps, metadata, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, title, author, target, string(types.ChangeStatusDraft), 0,
		string(depsJSON), string(metaJSON),
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, fmt.Errorf("change: create: %w", err)
	}

	return &types.Change{
		ID:             id,
		Title:          title,
		Author:         author,
		Target:         target,
		Status:         types.ChangeStatusDraft,
		CurrentVersion: 0,
		Dependencies:   deps,
		Metadata:       map[string]any{},
		CreatedAt:      now,
		UpdatedAt:      now,
	}, nil
}

// Get retrieves a change by ID, including all versions.
func (s *Store) Get(id string) (*types.Change, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.get(id)
}

func (s *Store) get(id string) (*types.Change, error) {
	var ch types.Change
	var depsStr, metaStr, createdStr, updatedStr sql.NullString

	err := s.db.QueryRow(`
		SELECT id, title, author, target, status, current_ver, deps, metadata, created_at, updated_at
		FROM changes WHERE id = ?`, id).Scan(
		&ch.ID, &ch.Title, &ch.Author, &ch.Target, &ch.Status,
		&ch.CurrentVersion, &depsStr, &metaStr, &createdStr, &updatedStr,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("change: not found: %s", id)
		}
		return nil, fmt.Errorf("change: get: %w", err)
	}

	if depsStr.Valid {
		json.Unmarshal([]byte(depsStr.String), &ch.Dependencies)
	}
	if metaStr.Valid {
		json.Unmarshal([]byte(metaStr.String), &ch.Metadata)
	}
	if createdStr.Valid {
		ch.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr.String)
	}
	if updatedStr.Valid {
		ch.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr.String)
	}

	versions, err := s.getVersions(id)
	if err != nil {
		return nil, err
	}
	ch.Versions = versions

	return &ch, nil
}

func (s *Store) getVersions(changeID string) ([]types.Version, error) {
	rows, err := s.db.Query(`
		SELECT version, base_seq, message, created_at, test_status, test_output
		FROM change_versions WHERE change_id = ? ORDER BY version`, changeID)
	if err != nil {
		return nil, fmt.Errorf("change: get versions: %w", err)
	}
	defer rows.Close()

	var versions []types.Version
	for rows.Next() {
		var v types.Version
		var msg, createdStr, testStatus, testOutput sql.NullString
		if err := rows.Scan(&v.Number, &v.BaseSeq, &msg, &createdStr, &testStatus, &testOutput); err != nil {
			return nil, fmt.Errorf("change: scan version: %w", err)
		}
		v.Message = msg.String
		if createdStr.Valid {
			v.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr.String)
		}
		if testStatus.Valid && testStatus.String != "" {
			v.TestResult = &types.TestResult{
				Status: types.TestStatus(testStatus.String),
				Output: testOutput.String,
			}
		}

		// Load operation seqs for this version.
		opRows, err := s.db.Query(`
			SELECT op_seq FROM version_operations WHERE change_id = ? AND version = ? ORDER BY op_seq`,
			changeID, v.Number)
		if err != nil {
			return nil, fmt.Errorf("change: get version ops: %w", err)
		}
		for opRows.Next() {
			var seq uint64
			if err := opRows.Scan(&seq); err != nil {
				opRows.Close()
				return nil, fmt.Errorf("change: scan op seq: %w", err)
			}
			v.Operations = append(v.Operations, seq)
		}
		opRows.Close()

		versions = append(versions, v)
	}

	return versions, rows.Err()
}

// AddVersion creates a new version of a change with the given operations.
func (s *Store) AddVersion(changeID string, baseSeq uint64, message string, opSeqs []uint64) (*types.Version, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ch, err := s.get(changeID)
	if err != nil {
		return nil, err
	}

	newVer := ch.CurrentVersion + 1
	now := time.Now().UTC()

	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("change: begin tx: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO change_versions (change_id, version, base_seq, message, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		changeID, newVer, baseSeq, message, now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, fmt.Errorf("change: insert version: %w", err)
	}

	for _, seq := range opSeqs {
		_, err = tx.Exec(`INSERT INTO version_operations (change_id, version, op_seq) VALUES (?, ?, ?)`,
			changeID, newVer, seq)
		if err != nil {
			return nil, fmt.Errorf("change: insert version op: %w", err)
		}
	}

	_, err = tx.Exec(`UPDATE changes SET current_ver = ?, updated_at = ? WHERE id = ?`,
		newVer, now.Format(time.RFC3339Nano), changeID)
	if err != nil {
		return nil, fmt.Errorf("change: update current ver: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("change: commit: %w", err)
	}

	return &types.Version{
		Number:     newVer,
		Operations: opSeqs,
		BaseSeq:    baseSeq,
		CreatedAt:  now,
		Message:    message,
	}, nil
}

// UpdateStatus changes the status of a change.
func (s *Store) UpdateStatus(id string, status types.ChangeStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	result, err := s.db.Exec(`UPDATE changes SET status = ?, updated_at = ? WHERE id = ?`,
		string(status), now.Format(time.RFC3339Nano), id)
	if err != nil {
		return fmt.Errorf("change: update status: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("change: not found: %s", id)
	}
	return nil
}

// List returns all changes, optionally filtered by status.
func (s *Store) List(statusFilter *types.ChangeStatus) ([]*types.Change, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query := `SELECT id FROM changes`
	var args []any
	if statusFilter != nil {
		query += ` WHERE status = ?`
		args = append(args, string(*statusFilter))
	}
	query += ` ORDER BY created_at DESC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("change: list: %w", err)
	}
	defer rows.Close()

	var changes []*types.Change
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("change: scan id: %w", err)
		}
		ch, err := s.get(id)
		if err != nil {
			return nil, err
		}
		changes = append(changes, ch)
	}
	return changes, rows.Err()
}

// GetDependencyChain returns the full dependency chain for a change, in topological order.
// It resolves transitive dependencies: if A depends on B and B depends on C,
// GetDependencyChain("A") returns [C, B].
func (s *Store) GetDependencyChain(id string) ([]*types.Change, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	visited := make(map[string]bool)
	var chain []*types.Change

	var resolve func(changeID string) error
	resolve = func(changeID string) error {
		if visited[changeID] {
			return nil
		}
		visited[changeID] = true

		ch, err := s.get(changeID)
		if err != nil {
			return err
		}

		// Resolve transitive dependencies first (depth-first).
		for _, depID := range ch.Dependencies {
			if err := resolve(depID); err != nil {
				return err
			}
		}

		chain = append(chain, ch)
		return nil
	}

	ch, err := s.get(id)
	if err != nil {
		return nil, err
	}

	for _, depID := range ch.Dependencies {
		if err := resolve(depID); err != nil {
			return nil, err
		}
	}

	return chain, nil
}

// AreDependenciesLanded checks if all dependencies of a change are landed.
func (s *Store) AreDependenciesLanded(id string) (bool, []string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ch, err := s.get(id)
	if err != nil {
		return false, nil, err
	}

	var notLanded []string
	for _, depID := range ch.Dependencies {
		dep, err := s.get(depID)
		if err != nil {
			return false, nil, fmt.Errorf("dependency %s not found: %w", depID, err)
		}
		if dep.Status != types.ChangeStatusLanded {
			notLanded = append(notLanded, depID)
		}
	}

	return len(notLanded) == 0, notLanded, nil
}

// UpdateMetadata merges the given metadata into the change's existing metadata.
func (s *Store) UpdateMetadata(id string, meta map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ch, err := s.get(id)
	if err != nil {
		return err
	}

	if ch.Metadata == nil {
		ch.Metadata = make(map[string]any)
	}
	for k, v := range meta {
		ch.Metadata[k] = v
	}

	metaJSON, _ := json.Marshal(ch.Metadata)
	now := time.Now().UTC()
	_, err = s.db.Exec(`UPDATE changes SET metadata = ?, updated_at = ? WHERE id = ?`,
		string(metaJSON), now.Format(time.RFC3339Nano), id)
	return err
}
