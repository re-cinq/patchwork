// Package log provides the append-only operation log backed by SQLite.
package log

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"

	_ "github.com/mattn/go-sqlite3"
)

// OpLog is an append-only, totally-ordered log of file operations.
type OpLog struct {
	db *sql.DB
	mu sync.Mutex // serializes writes
}

// Open creates or opens an operation log at the given SQLite database path.
func Open(dbPath string) (*OpLog, error) {
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("oplog: open db: %w", err)
	}

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("oplog: migrate: %w", err)
	}

	return &OpLog{db: db}, nil
}

func migrate(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS operations (
			seq          INTEGER PRIMARY KEY AUTOINCREMENT,
			timestamp    TEXT NOT NULL,
			agent_id     TEXT NOT NULL,
			change_id    TEXT NOT NULL,
			version      INTEGER NOT NULL,
			op_type      TEXT NOT NULL,
			path         TEXT NOT NULL,
			content_hash TEXT,
			diff_hash    TEXT,
			old_path     TEXT,
			parent_seq   INTEGER NOT NULL,
			metadata     TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_ops_change ON operations(change_id, version);
		CREATE INDEX IF NOT EXISTS idx_ops_path ON operations(path);
	`)
	return err
}

// Append adds a new operation to the log and returns it with its assigned sequence number.
func (l *OpLog) Append(op *types.Operation) (*types.Operation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	metaJSON, err := json.Marshal(op.Metadata)
	if err != nil {
		return nil, fmt.Errorf("oplog: marshal metadata: %w", err)
	}

	now := time.Now().UTC()
	result, err := l.db.Exec(`
		INSERT INTO operations (timestamp, agent_id, change_id, version, op_type, path, content_hash, diff_hash, old_path, parent_seq, metadata)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		now.Format(time.RFC3339Nano),
		op.AgentID,
		op.ChangeID,
		op.Version,
		string(op.OpType),
		op.Path,
		nullStr(op.ContentHash),
		nullStr(op.DiffHash),
		nullStr(op.OldPath),
		op.ParentSeq,
		string(metaJSON),
	)
	if err != nil {
		return nil, fmt.Errorf("oplog: insert: %w", err)
	}

	seq, err := result.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("oplog: last insert id: %w", err)
	}

	out := *op
	out.ID = uint64(seq)
	out.Timestamp = now
	return &out, nil
}

// Get retrieves a single operation by sequence number.
func (l *OpLog) Get(seq uint64) (*types.Operation, error) {
	row := l.db.QueryRow(`SELECT seq, timestamp, agent_id, change_id, version, op_type, path, content_hash, diff_hash, old_path, parent_seq, metadata FROM operations WHERE seq = ?`, seq)
	return scanOp(row)
}

// GetRange returns operations with sequence numbers in [fromSeq, toSeq].
func (l *OpLog) GetRange(fromSeq, toSeq uint64) ([]*types.Operation, error) {
	rows, err := l.db.Query(`
		SELECT seq, timestamp, agent_id, change_id, version, op_type, path, content_hash, diff_hash, old_path, parent_seq, metadata
		FROM operations WHERE seq >= ? AND seq <= ? ORDER BY seq`, fromSeq, toSeq)
	if err != nil {
		return nil, fmt.Errorf("oplog: query range: %w", err)
	}
	defer rows.Close()
	return scanOps(rows)
}

// GetSince returns all operations after the given sequence number.
func (l *OpLog) GetSince(afterSeq uint64) ([]*types.Operation, error) {
	rows, err := l.db.Query(`
		SELECT seq, timestamp, agent_id, change_id, version, op_type, path, content_hash, diff_hash, old_path, parent_seq, metadata
		FROM operations WHERE seq > ? ORDER BY seq`, afterSeq)
	if err != nil {
		return nil, fmt.Errorf("oplog: query since: %w", err)
	}
	defer rows.Close()
	return scanOps(rows)
}

// GetByChange returns all operations for a given change ID and version.
func (l *OpLog) GetByChange(changeID string, version uint32) ([]*types.Operation, error) {
	rows, err := l.db.Query(`
		SELECT seq, timestamp, agent_id, change_id, version, op_type, path, content_hash, diff_hash, old_path, parent_seq, metadata
		FROM operations WHERE change_id = ? AND version = ? ORDER BY seq`, changeID, version)
	if err != nil {
		return nil, fmt.Errorf("oplog: query by change: %w", err)
	}
	defer rows.Close()
	return scanOps(rows)
}

// GetByPath returns all operations affecting a given file path.
func (l *OpLog) GetByPath(path string) ([]*types.Operation, error) {
	rows, err := l.db.Query(`
		SELECT seq, timestamp, agent_id, change_id, version, op_type, path, content_hash, diff_hash, old_path, parent_seq, metadata
		FROM operations WHERE path = ? ORDER BY seq`, path)
	if err != nil {
		return nil, fmt.Errorf("oplog: query by path: %w", err)
	}
	defer rows.Close()
	return scanOps(rows)
}

// Head returns the current highest sequence number, or 0 if the log is empty.
func (l *OpLog) Head() (uint64, error) {
	var seq sql.NullInt64
	err := l.db.QueryRow(`SELECT MAX(seq) FROM operations`).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("oplog: head: %w", err)
	}
	if !seq.Valid {
		return 0, nil
	}
	return uint64(seq.Int64), nil
}

// Close closes the underlying database.
func (l *OpLog) Close() error {
	return l.db.Close()
}

// scanner interface satisfied by both *sql.Row and iterating *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

func scanOp(s scanner) (*types.Operation, error) {
	var op types.Operation
	var ts string
	var contentHash, diffHash, oldPath, metaStr sql.NullString

	err := s.Scan(
		&op.ID, &ts, &op.AgentID, &op.ChangeID, &op.Version,
		&op.OpType, &op.Path, &contentHash, &diffHash, &oldPath,
		&op.ParentSeq, &metaStr,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("oplog: not found")
		}
		return nil, fmt.Errorf("oplog: scan: %w", err)
	}

	op.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
	op.ContentHash = contentHash.String
	op.DiffHash = diffHash.String
	op.OldPath = oldPath.String

	if metaStr.Valid && metaStr.String != "" && metaStr.String != "null" {
		var meta map[string]any
		if err := json.Unmarshal([]byte(metaStr.String), &meta); err == nil {
			op.Metadata = meta
		}
	}

	return &op, nil
}

func scanOps(rows *sql.Rows) ([]*types.Operation, error) {
	var ops []*types.Operation
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}
