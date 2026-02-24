package view

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func newTestCache(t *testing.T) *Cache {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	// Create the cache table.
	db.Exec(`CREATE TABLE IF NOT EXISTS view_cache (
		view_id      TEXT NOT NULL,
		path         TEXT NOT NULL,
		seq          INTEGER NOT NULL,
		content_hash TEXT NOT NULL,
		PRIMARY KEY (view_id, path)
	)`)

	return NewCache(db)
}

func TestCachePutAndGet(t *testing.T) {
	c := newTestCache(t)

	if err := c.Put("v1", "main.go", "abc123", 42); err != nil {
		t.Fatal(err)
	}

	hash, seq, ok := c.Get("v1", "main.go")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if hash != "abc123" {
		t.Fatalf("hash: got %q, want abc123", hash)
	}
	if seq != 42 {
		t.Fatalf("seq: got %d, want 42", seq)
	}
}

func TestCacheGetMiss(t *testing.T) {
	c := newTestCache(t)

	_, _, ok := c.Get("v1", "nonexistent.go")
	if ok {
		t.Fatal("expected cache miss")
	}
}

func TestCacheDelete(t *testing.T) {
	c := newTestCache(t)

	c.Put("v1", "main.go", "abc123", 42)
	c.Delete("v1", "main.go")

	_, _, ok := c.Get("v1", "main.go")
	if ok {
		t.Fatal("expected cache miss after delete")
	}
}

func TestCacheInvalidateView(t *testing.T) {
	c := newTestCache(t)

	c.Put("v1", "a.go", "h1", 1)
	c.Put("v1", "b.go", "h2", 1)
	c.Put("v2", "c.go", "h3", 1)

	c.InvalidateView("v1")

	_, _, ok := c.Get("v1", "a.go")
	if ok {
		t.Fatal("v1/a.go should be invalidated")
	}
	_, _, ok = c.Get("v1", "b.go")
	if ok {
		t.Fatal("v1/b.go should be invalidated")
	}

	// v2 should be unaffected.
	_, _, ok = c.Get("v2", "c.go")
	if !ok {
		t.Fatal("v2/c.go should still be cached")
	}
}

func TestCacheInvalidatePath(t *testing.T) {
	c := newTestCache(t)

	c.Put("v1", "shared.go", "h1", 1)
	c.Put("v2", "shared.go", "h2", 1)
	c.Put("v1", "other.go", "h3", 1)

	c.InvalidatePath("shared.go")

	_, _, ok := c.Get("v1", "shared.go")
	if ok {
		t.Fatal("v1/shared.go should be invalidated")
	}
	_, _, ok = c.Get("v2", "shared.go")
	if ok {
		t.Fatal("v2/shared.go should be invalidated")
	}

	// other.go should be unaffected.
	_, _, ok = c.Get("v1", "other.go")
	if !ok {
		t.Fatal("v1/other.go should still be cached")
	}
}

func TestCacheGetTree(t *testing.T) {
	c := newTestCache(t)

	c.Put("v1", "a.go", "h1", 10)
	c.Put("v1", "b.go", "h2", 20)
	c.Put("v1", "c.go", "h3", 15)

	tree, maxSeq, err := c.GetTree("v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree) != 3 {
		t.Fatalf("tree size: got %d, want 3", len(tree))
	}
	if tree["a.go"] != "h1" {
		t.Fatalf("a.go: got %q", tree["a.go"])
	}
	if maxSeq != 20 {
		t.Fatalf("maxSeq: got %d, want 20", maxSeq)
	}
}

func TestCacheUpdate(t *testing.T) {
	c := newTestCache(t)

	c.Put("v1", "main.go", "h1", 10)
	c.Put("v1", "main.go", "h2", 20) // update

	hash, seq, ok := c.Get("v1", "main.go")
	if !ok {
		t.Fatal("expected cache hit")
	}
	if hash != "h2" {
		t.Fatalf("hash: got %q, want h2", hash)
	}
	if seq != 20 {
		t.Fatalf("seq: got %d, want 20", seq)
	}
}
