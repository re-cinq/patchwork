package gitbridge

import (
	"strings"
	"testing"

	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

func newTestBridge(t *testing.T) (*Bridge, *server.Server) {
	t.Helper()
	dir := t.TempDir()
	srv, err := server.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return New(srv), srv
}

func storeBlob(t *testing.T, srv *server.Server, content string) string {
	t.Helper()
	hash, err := srv.Blobs.Put([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestListRefsEmpty(t *testing.T) {
	b, _ := newTestBridge(t)

	refs, err := b.ListRefs()
	if err != nil {
		t.Fatal(err)
	}

	// Should have at least HEAD and main.
	refNames := make(map[string]bool)
	for _, ref := range refs {
		refNames[ref.Name] = true
	}

	if !refNames["refs/heads/main"] {
		t.Fatal("expected refs/heads/main")
	}
	if !refNames["HEAD"] {
		t.Fatal("expected HEAD")
	}
}

func TestListRefsWithChanges(t *testing.T) {
	b, srv := newTestBridge(t)

	// Create two changes.
	srv.CreateChange("feature-a", "Feature A", "agent-1", "main", nil)
	srv.CreateChange("feature-b", "Feature B", "agent-2", "main", nil)

	// Land feature-a so it shouldn't show as a branch.
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-1", ChangeID: "feature-a", Version: 1,
		OpType: types.OpFileCreate, Path: "a.go",
		ContentHash: storeBlob(t, srv, "package a"),
		ParentSeq:   0,
	})
	srv.AddVersion("feature-a", op.ID, "impl", []uint64{op.ID})
	srv.LandChange("feature-a")

	refs, err := b.ListRefs()
	if err != nil {
		t.Fatal(err)
	}

	refNames := make(map[string]bool)
	for _, ref := range refs {
		refNames[ref.Name] = true
	}

	if refNames["refs/heads/change/feature-a"] {
		t.Fatal("landed change should not appear as a branch")
	}
	if !refNames["refs/heads/change/feature-b"] {
		t.Fatal("open change should appear as a branch")
	}
}

func TestBuildMainTree(t *testing.T) {
	b, srv := newTestBridge(t)

	// Land some files.
	srv.CreateChange("init", "Initial", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "main.go",
		ContentHash: storeBlob(t, srv, "package main"),
		ParentSeq:   0,
	})
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "init", Version: 1,
		OpType: types.OpFileCreate, Path: "util.go",
		ContentHash: storeBlob(t, srv, "package util"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("init", op2.ID, "initial", []uint64{op1.ID, op2.ID})
	srv.LandChange("init")

	tree, err := b.buildMainTree()
	if err != nil {
		t.Fatal(err)
	}

	if len(tree) != 2 {
		t.Fatalf("tree entries: got %d, want 2", len(tree))
	}

	// Should be sorted by name.
	if tree[0].Name != "main.go" {
		t.Fatalf("first entry: got %q, want main.go", tree[0].Name)
	}
	if tree[1].Name != "util.go" {
		t.Fatalf("second entry: got %q, want util.go", tree[1].Name)
	}
}

func TestExportChange(t *testing.T) {
	b, srv := newTestBridge(t)

	srv.CreateChange("my-change", "My Change", "agent-1", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "agent-1", ChangeID: "my-change", Version: 1,
		OpType: types.OpFileCreate, Path: "new-file.go",
		ContentHash: storeBlob(t, srv, "package newfile\n"),
		ParentSeq:   0,
	})
	srv.AddVersion("my-change", op.ID, "add file", []uint64{op.ID})

	patches, err := b.ExportChange("my-change")
	if err != nil {
		t.Fatal(err)
	}

	if len(patches) != 1 {
		t.Fatalf("patches: got %d, want 1", len(patches))
	}
	if patches[0].Path != "new-file.go" {
		t.Fatalf("path: got %q", patches[0].Path)
	}
	if string(patches[0].Content) != "package newfile\n" {
		t.Fatalf("content: got %q", patches[0].Content)
	}
}

func TestImportCommit(t *testing.T) {
	b, srv := newTestBridge(t)

	srv.CreateChange("import-test", "Import Test", "agent-1", "main", nil)

	files := map[string][]byte{
		"imported.go": []byte("package imported\n"),
		"helper.go":   []byte("package helper\n"),
	}

	ops, err := b.ImportCommit("import-test", "git-user", files, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(ops) != 2 {
		t.Fatalf("ops: got %d, want 2", len(ops))
	}

	// Change should have a new version.
	ch, _ := srv.GetChange("import-test")
	if ch.CurrentVersion != 1 {
		t.Fatalf("version: got %d, want 1", ch.CurrentVersion)
	}
}

func TestImportCommitWithDeletion(t *testing.T) {
	b, srv := newTestBridge(t)

	// Land a base file first.
	srv.CreateChange("base", "Base", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "delete-me.go",
		ContentHash: storeBlob(t, srv, "package deleteme"),
		ParentSeq:   0,
	})
	srv.AddVersion("base", op.ID, "base", []uint64{op.ID})
	srv.LandChange("base")

	// Import a commit that deletes the file and adds a new one.
	srv.CreateChange("cleanup", "Cleanup", "agent-1", "main", nil)

	files := map[string][]byte{
		"replacement.go": []byte("package replacement\n"),
	}
	deleted := []string{"delete-me.go"}

	ops, err := b.ImportCommit("cleanup", "git-user", files, deleted)
	if err != nil {
		t.Fatal(err)
	}

	if len(ops) != 2 {
		t.Fatalf("ops: got %d, want 2 (1 create + 1 delete)", len(ops))
	}

	// Verify one is a create and one is a delete.
	types := make(map[string]int)
	for _, op := range ops {
		types[string(op.OpType)]++
	}
	if types["create"] != 1 || types["delete"] != 1 {
		t.Fatalf("op types: got %v", types)
	}
}

func TestSummary(t *testing.T) {
	b, srv := newTestBridge(t)

	srv.CreateChange("ch-1", "Change 1", "a", "main", nil)
	srv.CreateChange("ch-2", "Change 2", "b", "main", nil)

	summary, err := b.Summary()
	if err != nil {
		t.Fatal(err)
	}

	refCount := summary["ref_count"].(int)
	if refCount < 3 { // main + 2 changes
		t.Fatalf("ref_count: got %d, want >= 3", refCount)
	}
}

func TestFormatRefs(t *testing.T) {
	refs := []GitRef{
		{Name: "refs/heads/main", Target: "abc123def456"},
		{Name: "refs/heads/change/feature", Target: "789012345678"},
	}

	output := FormatRefs(refs)
	if !strings.Contains(output, "abc123def456\trefs/heads/main\n") {
		t.Fatalf("unexpected format: %q", output)
	}
	if !strings.Contains(output, "789012345678\trefs/heads/change/feature\n") {
		t.Fatalf("unexpected format: %q", output)
	}
}
