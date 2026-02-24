package view

import (
	"database/sql"
	"path/filepath"
	"sort"
	"testing"

	"github.com/re-cinq/patchwork/pkg/blob"
	"github.com/re-cinq/patchwork/pkg/change"
	"github.com/re-cinq/patchwork/pkg/log"
	"github.com/re-cinq/patchwork/pkg/types"

	_ "github.com/mattn/go-sqlite3"
)

type testEnv struct {
	oplog   *log.OpLog
	blobs   *blob.Store
	changes *change.Store
	engine  *Engine
}

func setup(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()

	oplog, err := log.Open(filepath.Join(dir, "oplog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { oplog.Close() })

	blobs, err := blob.NewStore(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite3", filepath.Join(dir, "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	cs, err := change.NewStore(db)
	if err != nil {
		t.Fatal(err)
	}

	engine, err := NewEngine(oplog, blobs, cs, db)
	if err != nil {
		t.Fatal(err)
	}

	return &testEnv{oplog: oplog, blobs: blobs, changes: cs, engine: engine}
}

func TestMaterializeEmptyView(t *testing.T) {
	env := setup(t)

	v := &types.View{
		ID:    "test-view",
		Owner: "agent-1",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	if err := env.engine.CreateView(v); err != nil {
		t.Fatal(err)
	}

	ft, err := env.engine.Materialize("test-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 0 {
		t.Fatalf("expected empty tree, got %d entries", len(ft.Entries))
	}
}

func TestMaterializeLandedChanges(t *testing.T) {
	env := setup(t)

	// Create a change and land it.
	env.changes.Create("ch-1", "Add files", "agent-1", "main", nil)

	h1, _ := env.blobs.Put([]byte("package main"))
	h2, _ := env.blobs.Put([]byte("// utils"))

	env.oplog.Append(&types.Operation{
		AgentID: "agent-1", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "main.go", ContentHash: h1, ParentSeq: 0,
	})
	env.oplog.Append(&types.Operation{
		AgentID: "agent-1", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "util.go", ContentHash: h2, ParentSeq: 1,
	})

	env.changes.AddVersion("ch-1", 0, "initial", []uint64{1, 2})
	env.changes.UpdateStatus("ch-1", types.ChangeStatusLanded)

	// Create a view.
	v := &types.View{
		ID:    "test-view",
		Owner: "agent-1",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	env.engine.CreateView(v)

	ft, err := env.engine.Materialize("test-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(ft.Entries))
	}

	// Sort for deterministic comparison.
	sort.Slice(ft.Entries, func(i, j int) bool {
		return ft.Entries[i].Path < ft.Entries[j].Path
	})
	if ft.Entries[0].Path != "main.go" {
		t.Fatalf("first entry: got %q, want %q", ft.Entries[0].Path, "main.go")
	}
}

func TestMaterializeWithOverlay(t *testing.T) {
	env := setup(t)

	// Create landed change with one file.
	env.changes.Create("ch-1", "Base", "a", "main", nil)
	h1, _ := env.blobs.Put([]byte("original"))
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "file.txt", ContentHash: h1, ParentSeq: 0,
	})
	env.changes.AddVersion("ch-1", 0, "base", []uint64{1})
	env.changes.UpdateStatus("ch-1", types.ChangeStatusLanded)

	// Create draft change that modifies the file.
	env.changes.Create("ch-2", "Edit", "b", "main", nil)
	h2, _ := env.blobs.Put([]byte("modified"))
	env.oplog.Append(&types.Operation{
		AgentID: "b", ChangeID: "ch-2", Version: 1,
		OpType: types.OpFileModify, Path: "file.txt", ContentHash: h2, ParentSeq: 1,
	})
	env.changes.AddVersion("ch-2", 1, "edit file", []uint64{2})

	// View with overlay.
	v := &types.View{
		ID:    "overlay-view",
		Owner: "b",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "ch-2", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	env.engine.CreateView(v)

	ft, err := env.engine.Materialize("overlay-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(ft.Entries))
	}
	if ft.Entries[0].ContentHash != h2 {
		t.Fatalf("content hash: got %q, want %q (modified)", ft.Entries[0].ContentHash, h2)
	}
}

func TestMaterializeFileDelete(t *testing.T) {
	env := setup(t)

	env.changes.Create("ch-1", "Add", "a", "main", nil)
	h1, _ := env.blobs.Put([]byte("content"))
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "file.txt", ContentHash: h1, ParentSeq: 0,
	})
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileDelete, Path: "file.txt", ParentSeq: 1,
	})
	env.changes.AddVersion("ch-1", 0, "add and delete", []uint64{1, 2})
	env.changes.UpdateStatus("ch-1", types.ChangeStatusLanded)

	v := &types.View{
		ID:    "del-view",
		Owner: "a",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	env.engine.CreateView(v)

	ft, err := env.engine.Materialize("del-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 0 {
		t.Fatalf("expected 0 entries after delete, got %d", len(ft.Entries))
	}
}

func TestMaterializeFileRename(t *testing.T) {
	env := setup(t)

	env.changes.Create("ch-1", "Rename", "a", "main", nil)
	h1, _ := env.blobs.Put([]byte("content"))
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "old.txt", ContentHash: h1, ParentSeq: 0,
	})
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileRename, Path: "new.txt", OldPath: "old.txt", ParentSeq: 1,
	})
	env.changes.AddVersion("ch-1", 0, "rename", []uint64{1, 2})
	env.changes.UpdateStatus("ch-1", types.ChangeStatusLanded)

	v := &types.View{
		ID:    "rename-view",
		Owner: "a",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	env.engine.CreateView(v)

	ft, err := env.engine.Materialize("rename-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(ft.Entries))
	}
	if ft.Entries[0].Path != "new.txt" {
		t.Fatalf("path: got %q, want %q", ft.Entries[0].Path, "new.txt")
	}
	if ft.Entries[0].ContentHash != h1 {
		t.Fatal("content hash should be preserved after rename")
	}
}

func TestReadFile(t *testing.T) {
	env := setup(t)

	env.changes.Create("ch-1", "Test", "a", "main", nil)
	h1, _ := env.blobs.Put([]byte("file content here"))
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "readme.md", ContentHash: h1, ParentSeq: 0,
	})
	env.changes.AddVersion("ch-1", 0, "add readme", []uint64{1})
	env.changes.UpdateStatus("ch-1", types.ChangeStatusLanded)

	v := &types.View{
		ID:    "read-view",
		Owner: "a",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	env.engine.CreateView(v)

	content, err := env.engine.ReadFile("read-view", "readme.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "file content here" {
		t.Fatalf("content: got %q, want %q", content, "file content here")
	}

	_, err = env.engine.ReadFile("read-view", "nonexistent.txt")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestCreateAndGetView(t *testing.T) {
	env := setup(t)

	v := &types.View{
		ID:    "v1",
		Owner: "agent-1",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtSeq, Seq: 42},
		Overlays: []types.Overlay{
			{ChangeID: "ch-1", Version: 2, Pin: true},
			{ChangeID: "ch-2", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyLastWrite,
	}
	if err := env.engine.CreateView(v); err != nil {
		t.Fatal(err)
	}

	got, err := env.engine.GetView("v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner != "agent-1" {
		t.Fatalf("owner: got %q", got.Owner)
	}
	if got.Base.Seq != 42 {
		t.Fatalf("base_seq: got %d", got.Base.Seq)
	}
	if len(got.Overlays) != 2 {
		t.Fatalf("overlays: got %d", len(got.Overlays))
	}
	if !got.Overlays[0].Pin {
		t.Fatal("first overlay should be pinned")
	}
	if got.ConflictPolicy != types.ConflictPolicyLastWrite {
		t.Fatalf("policy: got %q", got.ConflictPolicy)
	}
}

func TestDeleteView(t *testing.T) {
	env := setup(t)

	env.engine.CreateView(&types.View{
		ID: "v1", Owner: "a",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	if err := env.engine.DeleteView("v1"); err != nil {
		t.Fatal(err)
	}

	_, err := env.engine.GetView("v1")
	if err == nil {
		t.Fatal("expected error after delete")
	}
}

func TestMaterializeCaching(t *testing.T) {
	env := setup(t)

	// Create a landed change.
	env.changes.Create("ch-1", "Add files", "a", "main", nil)
	h1, _ := env.blobs.Put([]byte("package main"))
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "main.go", ContentHash: h1, ParentSeq: 0,
	})
	env.changes.AddVersion("ch-1", 0, "initial", []uint64{1})
	env.changes.UpdateStatus("ch-1", types.ChangeStatusLanded)

	// Create a persisted view.
	v := &types.View{
		ID:             "cached-view",
		Owner:          "a",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	env.engine.CreateView(v)

	// First materialization — populates cache.
	ft1, err := env.engine.Materialize("cached-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft1.Entries) != 1 {
		t.Fatalf("first: got %d entries, want 1", len(ft1.Entries))
	}

	// Second materialization — should use cache (same seq).
	ft2, err := env.engine.Materialize("cached-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft2.Entries) != 1 {
		t.Fatalf("second: got %d entries, want 1", len(ft2.Entries))
	}
	if ft2.Entries[0].ContentHash != h1 {
		t.Fatalf("cached hash mismatch")
	}

	// Add more content and verify incremental update.
	env.changes.Create("ch-2", "More", "a", "main", nil)
	h2, _ := env.blobs.Put([]byte("// utils"))
	env.oplog.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-2", Version: 1,
		OpType: types.OpFileCreate, Path: "util.go", ContentHash: h2, ParentSeq: 1,
	})
	env.changes.AddVersion("ch-2", 1, "add util", []uint64{2})
	env.changes.UpdateStatus("ch-2", types.ChangeStatusLanded)

	// Third materialization — should incrementally add the new file.
	ft3, err := env.engine.Materialize("cached-view")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft3.Entries) != 2 {
		t.Fatalf("third: got %d entries, want 2", len(ft3.Entries))
	}
}

func TestListViews(t *testing.T) {
	env := setup(t)

	env.engine.CreateView(&types.View{ID: "v1", Owner: "a", Base: types.ViewBase{Type: types.ViewBaseMainAtLatest}, ConflictPolicy: types.ConflictPolicyWarn})
	env.engine.CreateView(&types.View{ID: "v2", Owner: "b", Base: types.ViewBase{Type: types.ViewBaseMainAtLatest}, ConflictPolicy: types.ConflictPolicyWarn})
	env.engine.CreateView(&types.View{ID: "v3", Owner: "a", Base: types.ViewBase{Type: types.ViewBaseMainAtLatest}, ConflictPolicy: types.ConflictPolicyWarn})

	all, err := env.engine.ListViews("")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("all: got %d, want 3", len(all))
	}

	filtered, err := env.engine.ListViews("a")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 2 {
		t.Fatalf("filtered: got %d, want 2", len(filtered))
	}
}
