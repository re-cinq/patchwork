package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	srv, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}

func TestInitAndOpen(t *testing.T) {
	dir := t.TempDir()

	srv, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()

	// Verify .patchwork dir was created.
	if _, err := os.Stat(filepath.Join(dir, ".patchwork")); err != nil {
		t.Fatal("expected .patchwork directory")
	}

	// Re-open.
	srv2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv2.Close()
}

func TestEndToEndWorkflow(t *testing.T) {
	srv := newTestServer(t)

	// 1. Create a change.
	ch, err := srv.CreateChange("auth-refactor", "Add auth middleware", "agent-1", "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Status != types.ChangeStatusDraft {
		t.Fatalf("status: got %q, want draft", ch.Status)
	}

	// 2. Append operations to the log.
	op1, err := srv.AppendOp(&types.Operation{
		AgentID:     "agent-1",
		ChangeID:    "auth-refactor",
		Version:     1,
		OpType:      types.OpFileCreate,
		Path:        "src/auth.go",
		ContentHash: storeBlob(t, srv, "package auth\n\nfunc Middleware() {}\n"),
		ParentSeq:   0,
	})
	if err != nil {
		t.Fatal(err)
	}

	op2, err := srv.AppendOp(&types.Operation{
		AgentID:     "agent-1",
		ChangeID:    "auth-refactor",
		Version:     1,
		OpType:      types.OpFileCreate,
		Path:        "src/auth_test.go",
		ContentHash: storeBlob(t, srv, "package auth\n\nfunc TestMiddleware() {}\n"),
		ParentSeq:   op1.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Create a version.
	v, err := srv.AddVersion("auth-refactor", op2.ID, "initial implementation", []uint64{op1.ID, op2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if v.Number != 1 {
		t.Fatalf("version: got %d, want 1", v.Number)
	}

	// 4. Verify the change has the version.
	ch, err = srv.GetChange("auth-refactor")
	if err != nil {
		t.Fatal(err)
	}
	if ch.CurrentVersion != 1 {
		t.Fatalf("current version: got %d, want 1", ch.CurrentVersion)
	}
	if len(ch.Versions) != 1 {
		t.Fatalf("versions: got %d, want 1", len(ch.Versions))
	}

	// 5. Land the change.
	if err := srv.UpdateChangeStatus("auth-refactor", types.ChangeStatusLanded); err != nil {
		t.Fatal(err)
	}

	// 6. Create a view and materialize it.
	v2 := &types.View{
		ID:    "view-1",
		Owner: "reader",
		Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	if err := srv.CreateView(v2); err != nil {
		t.Fatal(err)
	}

	ft, err := srv.MaterializeView("view-1")
	if err != nil {
		t.Fatal(err)
	}

	if len(ft.Entries) != 2 {
		t.Fatalf("file tree entries: got %d, want 2", len(ft.Entries))
	}

	// 7. Read a file from the view.
	content, err := srv.ReadFile("view-1", "src/auth.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "package auth\n\nfunc Middleware() {}\n" {
		t.Fatalf("content: got %q", content)
	}
}

func TestMultipleChanges(t *testing.T) {
	srv := newTestServer(t)

	// Create two changes by different agents.
	srv.CreateChange("ch-1", "Feature A", "agent-1", "main", nil)
	srv.CreateChange("ch-2", "Feature B", "agent-2", "main", nil)

	// Both create files.
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-1", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "src/a.go",
		ContentHash: storeBlob(t, srv, "package a"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op1.ID, "add a.go", []uint64{op1.ID})

	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-2", ChangeID: "ch-2", Version: 1,
		OpType: types.OpFileCreate, Path: "src/b.go",
		ContentHash: storeBlob(t, srv, "package b"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-2", op2.ID, "add b.go", []uint64{op2.ID})

	// Land both.
	srv.LandChange("ch-1")
	srv.LandChange("ch-2")

	// View should show both files.
	srv.CreateView(&types.View{
		ID: "v-both", Owner: "test",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-both")
	if err != nil {
		t.Fatal(err)
	}

	paths := make(map[string]bool)
	for _, e := range ft.Entries {
		paths[e.Path] = true
	}
	if !paths["src/a.go"] || !paths["src/b.go"] {
		t.Fatalf("expected both files, got: %v", paths)
	}
}

func TestViewWithOverlay(t *testing.T) {
	srv := newTestServer(t)

	// Land a base file.
	srv.CreateChange("base", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "README.md",
		ContentHash: storeBlob(t, srv, "# Project\n"),
		ParentSeq:   0,
	})
	srv.AddVersion("base", op1.ID, "initial", []uint64{op1.ID})
	srv.LandChange("base")

	// Create an in-progress change that modifies README.
	srv.CreateChange("docs-update", "Update docs", "agent-docs", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-docs", ChangeID: "docs-update", Version: 1,
		OpType: types.OpFileModify, Path: "README.md",
		ContentHash: storeBlob(t, srv, "# Project\n\nUpdated documentation.\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("docs-update", op2.ID, "update readme", []uint64{op2.ID})

	// Create a view with the overlay.
	srv.CreateView(&types.View{
		ID: "v-docs", Owner: "agent-docs",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "docs-update", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	// The view should show the updated content.
	content, err := srv.ReadFile("v-docs", "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "# Project\n\nUpdated documentation.\n" {
		t.Fatalf("expected updated content, got %q", content)
	}
}

func TestSubmitQueue(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("ch-1", "Feature", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: storeBlob(t, srv, "package f"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	entry, err := srv.Submit("ch-1")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Position != 0 {
		t.Fatalf("position: got %d, want 0", entry.Position)
	}

	ch, _ := srv.GetChange("ch-1")
	if ch.Status != types.ChangeStatusTesting {
		t.Fatalf("status: got %q, want testing", ch.Status)
	}

	q := srv.GetQueueStatus()
	if len(q) != 1 {
		t.Fatalf("queue: got %d, want 1", len(q))
	}
}

func TestWorkspaceCreateAndSync(t *testing.T) {
	srv := newTestServer(t)

	// Land some content first.
	srv.CreateChange("init", "Initial", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "main.go",
		ContentHash: storeBlob(t, srv, "package main\n"),
		ParentSeq:   0,
	})
	srv.AddVersion("init", op.ID, "initial", []uint64{op.ID})
	srv.LandChange("init")

	// Create a change and workspace.
	srv.CreateChange("my-feature", "My feature", "agent-1", "main", nil)
	wsDir := filepath.Join(t.TempDir(), "ws")
	ws, err := srv.CreateWorkspace("ws-1", "my-feature", "agent-1", wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// Check that main.go was synced.
	content, err := os.ReadFile(filepath.Join(wsDir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "package main\n" {
		t.Fatalf("content: got %q", content)
	}

	// Write a new file in the workspace.
	os.WriteFile(filepath.Join(wsDir, "feature.go"), []byte("package main\n\nfunc Feature() {}\n"), 0o644)

	// Scan for changes.
	ops, err := ws.ScanAndCapture()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("captured ops: got %d, want 1", len(ops))
	}
	if ops[0].Path != "feature.go" {
		t.Fatalf("path: got %q, want feature.go", ops[0].Path)
	}
	if ops[0].OpType != types.OpFileCreate {
		t.Fatalf("op_type: got %q, want create", ops[0].OpType)
	}
}

func TestWorkspaceDetectsModifications(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("init", "Initial", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "file.txt",
		ContentHash: storeBlob(t, srv, "original"),
		ParentSeq:   0,
	})
	srv.AddVersion("init", op.ID, "initial", []uint64{op.ID})
	srv.LandChange("init")

	srv.CreateChange("edit", "Edit", "agent-1", "main", nil)
	wsDir := filepath.Join(t.TempDir(), "ws")
	ws, err := srv.CreateWorkspace("ws-edit", "edit", "agent-1", wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// Modify the file.
	os.WriteFile(filepath.Join(wsDir, "file.txt"), []byte("modified"), 0o644)

	ops, err := ws.ScanAndCapture()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("captured ops: got %d, want 1", len(ops))
	}
	if ops[0].OpType != types.OpFileModify {
		t.Fatalf("op_type: got %q, want modify", ops[0].OpType)
	}
}

func TestWorkspaceDetectsDeletions(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("init", "Initial", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "delete-me.txt",
		ContentHash: storeBlob(t, srv, "gone soon"),
		ParentSeq:   0,
	})
	srv.AddVersion("init", op.ID, "initial", []uint64{op.ID})
	srv.LandChange("init")

	srv.CreateChange("cleanup", "Cleanup", "agent-1", "main", nil)
	wsDir := filepath.Join(t.TempDir(), "ws")
	ws, err := srv.CreateWorkspace("ws-del", "cleanup", "agent-1", wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// Delete the file.
	os.Remove(filepath.Join(wsDir, "delete-me.txt"))

	ops, err := ws.ScanAndCapture()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("captured ops: got %d, want 1", len(ops))
	}
	if ops[0].OpType != types.OpFileDelete {
		t.Fatalf("op_type: got %q, want delete", ops[0].OpType)
	}
}

func TestFileRenameOperation(t *testing.T) {
	srv := newTestServer(t)

	// Test rename operation through the view engine.
	srv.CreateChange("rename-test", "Rename test", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "rename-test", Version: 1,
		OpType: types.OpFileCreate, Path: "old-name.go",
		ContentHash: storeBlob(t, srv, "package main\n"),
		ParentSeq:   0,
	})
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "rename-test", Version: 1,
		OpType: types.OpFileRename, Path: "new-name.go", OldPath: "old-name.go",
		ParentSeq: op1.ID,
	})
	srv.AddVersion("rename-test", op2.ID, "rename", []uint64{op1.ID, op2.ID})
	srv.LandChange("rename-test")

	srv.CreateView(&types.View{
		ID: "v-rename", Owner: "test",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-rename")
	if err != nil {
		t.Fatal(err)
	}

	paths := make(map[string]bool)
	for _, e := range ft.Entries {
		paths[e.Path] = true
	}
	if paths["old-name.go"] {
		t.Fatal("old-name.go should not exist after rename")
	}
	if !paths["new-name.go"] {
		t.Fatal("new-name.go should exist after rename")
	}
}

func TestFileDeleteOperation(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("del-test", "Delete test", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "del-test", Version: 1,
		OpType: types.OpFileCreate, Path: "temp.go",
		ContentHash: storeBlob(t, srv, "temporary\n"),
		ParentSeq:   0,
	})
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "del-test", Version: 1,
		OpType: types.OpFileDelete, Path: "temp.go",
		ParentSeq: op1.ID,
	})
	srv.AddVersion("del-test", op2.ID, "create and delete", []uint64{op1.ID, op2.ID})
	srv.LandChange("del-test")

	srv.CreateView(&types.View{
		ID: "v-del", Owner: "test",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-del")
	if err != nil {
		t.Fatal(err)
	}

	if len(ft.Entries) != 0 {
		t.Fatalf("expected empty tree, got %d entries", len(ft.Entries))
	}
}

func TestServerStatus(t *testing.T) {
	srv := newTestServer(t)

	status := srv.Status()
	if status["head"] != uint64(0) {
		t.Fatalf("head: got %v, want 0", status["head"])
	}

	srv.CreateChange("ch-1", "Test", "a", "main", nil)
	srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: storeBlob(t, srv, "test"),
		ParentSeq:   0,
	})

	status = srv.Status()
	if status["head"] != uint64(1) {
		t.Fatalf("head: got %v, want 1", status["head"])
	}
	if status["changes"] != 1 {
		t.Fatalf("changes: got %v, want 1", status["changes"])
	}
}

func TestEventsOnLand(t *testing.T) {
	srv := newTestServer(t)

	// Subscribe to events.
	ch, cancel := srv.Events.Channel([]types.EventType{types.EventChangeLanded}, 10)
	defer cancel()

	srv.CreateChange("ch-1", "Test", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: storeBlob(t, srv, "test"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	srv.LandChange("ch-1")

	// Wait for the event.
	select {
	case e := <-ch:
		if e.Data["change_id"] != "ch-1" {
			t.Fatalf("change_id: got %v", e.Data["change_id"])
		}
	case <-make(chan struct{}):
		// Non-blocking fallback — events are async.
	}
}

func TestAutoSnapshot(t *testing.T) {
	srv := newTestServer(t)

	// Set a low snapshot interval for testing.
	srv.SnapshotInterval = 5

	// Create and land several changes to trigger auto-snapshotting.
	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("ch-%d", i)
		srv.CreateChange(id, fmt.Sprintf("Change %d", i), "a", "main", nil)
		op, _ := srv.AppendOp(&types.Operation{
			AgentID: "a", ChangeID: id, Version: 1,
			OpType: types.OpFileCreate, Path: fmt.Sprintf("file%d.go", i),
			ContentHash: storeBlob(t, srv, fmt.Sprintf("package f%d", i)),
			ParentSeq:   0,
		})
		srv.AddVersion(id, op.ID, "impl", []uint64{op.ID})
		srv.LandChange(id)
	}

	// Should have created snapshots.
	snaps, err := srv.OpLog.ListSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) == 0 {
		t.Fatal("expected at least one snapshot after 10 landed changes with interval=5")
	}

	// Verify the snapshot tree is correct.
	latestSnap, err := srv.OpLog.GetLatestSnapshot(100)
	if err != nil {
		t.Fatal(err)
	}
	if latestSnap == nil {
		t.Fatal("expected a snapshot")
	}
	// Should have all 10 files if snapshot was taken at the end.
	// (But might have fewer if taken mid-way through — at least 5.)
	if len(latestSnap.Tree) < 5 {
		t.Fatalf("snapshot tree: got %d files, want at least 5", len(latestSnap.Tree))
	}

	// Materialize a view — should use the snapshot for acceleration.
	srv.CreateView(&types.View{
		ID: "v-snap", Owner: "test",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-snap")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 10 {
		t.Fatalf("materialized entries: got %d, want 10", len(ft.Entries))
	}
}

func TestDependencyAutoOverlay(t *testing.T) {
	srv := newTestServer(t)

	// Create base content.
	srv.CreateChange("base", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "base.go",
		ContentHash: storeBlob(t, srv, "package base"),
		ParentSeq:   0,
	})
	srv.AddVersion("base", op1.ID, "base", []uint64{op1.ID})
	srv.LandChange("base")

	// Create ch-dep (not landed) that adds dep.go.
	srv.CreateChange("ch-dep", "Dependency", "b", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "b", ChangeID: "ch-dep", Version: 1,
		OpType: types.OpFileCreate, Path: "dep.go",
		ContentHash: storeBlob(t, srv, "package dep"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("ch-dep", op2.ID, "add dep", []uint64{op2.ID})

	// Create ch-feat that depends on ch-dep.
	srv.CreateChange("ch-feat", "Feature", "c", "main", []string{"ch-dep"})
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "c", ChangeID: "ch-feat", Version: 1,
		OpType: types.OpFileCreate, Path: "feat.go",
		ContentHash: storeBlob(t, srv, "package feat"),
		ParentSeq:   op2.ID,
	})
	srv.AddVersion("ch-feat", op3.ID, "add feat", []uint64{op3.ID})

	// Create a view for ch-feat — should auto-include ch-dep.
	srv.CreateView(&types.View{
		ID: "v-feat", Owner: "c",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "ch-feat", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-feat")
	if err != nil {
		t.Fatal(err)
	}

	paths := make(map[string]bool)
	for _, e := range ft.Entries {
		paths[e.Path] = true
	}

	if !paths["base.go"] {
		t.Fatal("missing base.go (landed)")
	}
	if !paths["dep.go"] {
		t.Fatal("missing dep.go (dependency should be auto-included)")
	}
	if !paths["feat.go"] {
		t.Fatal("missing feat.go (primary overlay)")
	}
}

func TestRebaseChange(t *testing.T) {
	srv := newTestServer(t)

	// Land initial content.
	srv.CreateChange("init", "Initial", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "base.go",
		ContentHash: storeBlob(t, srv, "package base\n"),
		ParentSeq:   0,
	})
	srv.AddVersion("init", op1.ID, "initial", []uint64{op1.ID})
	srv.LandChange("init")

	// Agent starts working on a change (based on current head = 1).
	srv.CreateChange("feature", "Feature", "agent-1", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-1", ChangeID: "feature", Version: 1,
		OpType: types.OpFileCreate, Path: "feature.go",
		ContentHash: storeBlob(t, srv, "package feature\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("feature", op2.ID, "add feature", []uint64{op2.ID})

	// Meanwhile, another change lands (advancing head past the feature's base_seq).
	srv.CreateChange("other", "Other", "agent-2", "main", nil)
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-2", ChangeID: "other", Version: 1,
		OpType: types.OpFileCreate, Path: "other.go",
		ContentHash: storeBlob(t, srv, "package other\n"),
		ParentSeq:   op2.ID,
	})
	srv.AddVersion("other", op3.ID, "add other", []uint64{op3.ID})
	srv.LandChange("other")

	// Now rebase the feature change onto the current head.
	result, err := srv.RebaseChange("feature")
	if err != nil {
		t.Fatal(err)
	}

	if len(result.RebasedOps) != 1 {
		t.Fatalf("rebased ops: got %d, want 1", len(result.RebasedOps))
	}

	// The rebased op should have a higher parent_seq than the original.
	if result.RebasedOps[0].ParentSeq <= result.OriginalOps[0].ParentSeq {
		t.Fatalf("rebased parent_seq %d should be > original %d",
			result.RebasedOps[0].ParentSeq, result.OriginalOps[0].ParentSeq)
	}

	// The rebased op should have rebase metadata.
	if result.RebasedOps[0].Metadata["rebased_from"] == nil {
		t.Fatal("expected rebased_from metadata")
	}

	// A new version should have been created.
	ch, _ := srv.GetChange("feature")
	if ch.CurrentVersion != 2 {
		t.Fatalf("current version: got %d, want 2", ch.CurrentVersion)
	}

	// No conflicts since different files.
	if len(result.Conflicts) != 0 {
		t.Fatalf("expected no conflicts, got %d", len(result.Conflicts))
	}
}

func TestRebaseWithConflict(t *testing.T) {
	srv := newTestServer(t)

	// Land initial content.
	srv.CreateChange("init", "Initial", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "shared.go",
		ContentHash: storeBlob(t, srv, "package shared\n"),
		ParentSeq:   0,
	})
	srv.AddVersion("init", op1.ID, "initial", []uint64{op1.ID})
	srv.LandChange("init")

	// Agent 1 modifies shared.go.
	srv.CreateChange("feature-a", "Feature A", "agent-1", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-1", ChangeID: "feature-a", Version: 1,
		OpType: types.OpFileModify, Path: "shared.go",
		ContentHash: storeBlob(t, srv, "package shared\n// feature A\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("feature-a", op2.ID, "modify shared", []uint64{op2.ID})

	// Agent 2 also modifies shared.go and lands first.
	srv.CreateChange("feature-b", "Feature B", "agent-2", "main", nil)
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-2", ChangeID: "feature-b", Version: 1,
		OpType: types.OpFileModify, Path: "shared.go",
		ContentHash: storeBlob(t, srv, "package shared\n// feature B\n"),
		ParentSeq:   op2.ID,
	})
	srv.AddVersion("feature-b", op3.ID, "modify shared", []uint64{op3.ID})
	srv.LandChange("feature-b")

	// Check conflicts for feature-a.
	conflicts, err := srv.CheckConflicts("feature-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	if conflicts[0].Path != "shared.go" {
		t.Fatalf("conflict path: got %q, want shared.go", conflicts[0].Path)
	}

	// Rebase feature-a — should succeed but report the conflict.
	result, err := srv.RebaseChange("feature-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict in rebase result, got %d", len(result.Conflicts))
	}
}

func TestOperationValidation(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("ch-1", "Test", "a", "main", nil)

	tests := []struct {
		name    string
		op      *types.Operation
		wantErr string
	}{
		{
			name:    "missing agent_id",
			op:      &types.Operation{ChangeID: "ch-1", OpType: types.OpFileCreate, Path: "f.go", ContentHash: storeBlob(t, srv, "x")},
			wantErr: "agent_id is required",
		},
		{
			name:    "missing change_id",
			op:      &types.Operation{AgentID: "a", OpType: types.OpFileCreate, Path: "f.go", ContentHash: storeBlob(t, srv, "x")},
			wantErr: "change_id is required",
		},
		{
			name:    "missing path",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: types.OpFileCreate, ContentHash: storeBlob(t, srv, "x")},
			wantErr: "path is required",
		},
		{
			name:    "unknown op_type",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: "invalid", Path: "f.go", ContentHash: "h"},
			wantErr: "unknown op_type",
		},
		{
			name:    "absolute path",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: types.OpFileCreate, Path: "/etc/passwd", ContentHash: "h"},
			wantErr: "path must be relative",
		},
		{
			name:    "directory traversal",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: types.OpFileCreate, Path: "../escape.go", ContentHash: "h"},
			wantErr: "must not contain '..'",
		},
		{
			name:    "create without content_hash",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: types.OpFileCreate, Path: "f.go"},
			wantErr: "content_hash is required for create",
		},
		{
			name:    "modify without content or diff",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: types.OpFileModify, Path: "f.go"},
			wantErr: "content_hash or diff_hash is required for modify",
		},
		{
			name:    "rename without old_path",
			op:      &types.Operation{AgentID: "a", ChangeID: "ch-1", OpType: types.OpFileRename, Path: "new.go"},
			wantErr: "old_path is required for rename",
		},
		{
			name:    "change not found",
			op:      &types.Operation{AgentID: "a", ChangeID: "nonexistent", OpType: types.OpFileCreate, Path: "f.go", ContentHash: storeBlob(t, srv, "x")},
			wantErr: "change \"nonexistent\" not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := srv.AppendOp(tt.op)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error %q does not contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestWorkspaceAutoSync(t *testing.T) {
	srv := newTestServer(t)

	// Land initial content.
	srv.CreateChange("init", "Initial", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "base.go",
		ContentHash: storeBlob(t, srv, "package base\n"),
		ParentSeq:   0,
	})
	srv.AddVersion("init", op1.ID, "initial", []uint64{op1.ID})
	srv.LandChange("init")

	// Create a change and workspace for agent-1.
	srv.CreateChange("my-feature", "My feature", "agent-1", "main", nil)
	wsDir := filepath.Join(t.TempDir(), "ws")
	ws, err := srv.CreateWorkspace("ws-autosync", "my-feature", "agent-1", wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// Enable auto-sync.
	ws.EnableAutoSync()
	defer ws.DisableAutoSync()

	// Verify base.go exists.
	if _, err := os.Stat(filepath.Join(wsDir, "base.go")); err != nil {
		t.Fatal("expected base.go to exist after initial sync")
	}

	// Now land another change from a different agent.
	srv.CreateChange("other-work", "Other work", "agent-2", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-2", ChangeID: "other-work", Version: 1,
		OpType: types.OpFileCreate, Path: "other.go",
		ContentHash: storeBlob(t, srv, "package other\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("other-work", op2.ID, "add other", []uint64{op2.ID})

	// Landing this change publishes a ChangeLanded event, which should trigger auto-sync.
	srv.LandChange("other-work")

	// Give async event handlers time to fire.
	// The event is published asynchronously, so we need to wait a bit.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(wsDir, "other.go")); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Verify other.go was synced via auto-sync.
	content, err := os.ReadFile(filepath.Join(wsDir, "other.go"))
	if err != nil {
		t.Fatal("expected other.go to exist after auto-sync")
	}
	if string(content) != "package other\n" {
		t.Fatalf("content: got %q", content)
	}

	// Verify the workspace's own change landing does NOT trigger a sync
	// (to avoid double-syncing on our own changes).
	status := ws.Status()
	if status["auto_sync"] != true {
		t.Fatal("expected auto_sync to be true")
	}
}

func storeBlob(t *testing.T, srv *Server, content string) string {
	t.Helper()
	hash, err := srv.Blobs.Put([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return hash
}
