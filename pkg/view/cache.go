package view

import (
	"database/sql"
)

// Cache provides incremental view materialization using a SQLite-backed cache.
// Instead of replaying the entire operation log on every materialization,
// the cache stores the last-known content hash for each file in each view.
type Cache struct {
	db *sql.DB
}

// NewCache creates a view cache backed by the given database.
func NewCache(db *sql.DB) *Cache {
	return &Cache{db: db}
}

// Get retrieves the cached content hash for a file in a view.
// Returns ("", false) if not cached.
func (c *Cache) Get(viewID, path string) (contentHash string, validSeq uint64, ok bool) {
	var hash string
	var seq uint64
	err := c.db.QueryRow(
		`SELECT content_hash, seq FROM view_cache WHERE view_id = ? AND path = ?`,
		viewID, path,
	).Scan(&hash, &seq)
	if err != nil {
		return "", 0, false
	}
	return hash, seq, true
}

// Put stores or updates a cached entry.
func (c *Cache) Put(viewID, path, contentHash string, seq uint64) error {
	_, err := c.db.Exec(`
		INSERT OR REPLACE INTO view_cache (view_id, path, content_hash, seq)
		VALUES (?, ?, ?, ?)`,
		viewID, path, contentHash, seq,
	)
	return err
}

// Delete removes a cached entry for a path.
func (c *Cache) Delete(viewID, path string) error {
	_, err := c.db.Exec(
		`DELETE FROM view_cache WHERE view_id = ? AND path = ?`,
		viewID, path,
	)
	return err
}

// InvalidateView clears all cached entries for a view.
func (c *Cache) InvalidateView(viewID string) error {
	_, err := c.db.Exec(`DELETE FROM view_cache WHERE view_id = ?`, viewID)
	return err
}

// InvalidatePath clears cached entries for a specific path across all views.
func (c *Cache) InvalidatePath(path string) error {
	_, err := c.db.Exec(`DELETE FROM view_cache WHERE path = ?`, path)
	return err
}

// GetTree returns all cached entries for a view.
func (c *Cache) GetTree(viewID string) (map[string]string, uint64, error) {
	rows, err := c.db.Query(
		`SELECT path, content_hash, seq FROM view_cache WHERE view_id = ?`,
		viewID,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	tree := make(map[string]string)
	var maxSeq uint64
	for rows.Next() {
		var path, hash string
		var seq uint64
		if err := rows.Scan(&path, &hash, &seq); err != nil {
			return nil, 0, err
		}
		tree[path] = hash
		if seq > maxSeq {
			maxSeq = seq
		}
	}

	return tree, maxSeq, rows.Err()
}
