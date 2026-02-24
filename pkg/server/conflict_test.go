package server

import (
	"strings"
	"testing"

	"github.com/re-cinq/patchwork/pkg/types"
)

func TestConflictDetectionWithMerge(t *testing.T) {
	srv := newTestServer(t)

	base := "line1\nline2\nline3\nline4\nline5\n"
	baseHash := storeBlob(t, srv, base)

	// Land a base change.
	srv.CreateChange("base", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "shared.go",
		ContentHash: baseHash, ParentSeq: 0,
	})
	srv.AddVersion("base", op1.ID, "base", []uint64{op1.ID})
	srv.LandChange("base")

	// Land a change that modifies line 2.
	srv.CreateChange("landed", "Landed change", "b", "main", nil)
	landedContent := "line1\nLANDED CHANGE\nline3\nline4\nline5\n"
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "b", ChangeID: "landed", Version: 1,
		OpType: types.OpFileModify, Path: "shared.go",
		ContentHash: storeBlob(t, srv, landedContent),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("landed", op2.ID, "landed change", []uint64{op2.ID})
	srv.LandChange("landed")

	// Create an in-progress change that modifies line 5 (no overlap).
	srv.CreateChange("draft", "Draft change", "c", "main", nil)
	draftContent := "line1\nline2\nline3\nline4\nDRAFT CHANGE\n"
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "c", ChangeID: "draft", Version: 1,
		OpType: types.OpFileModify, Path: "shared.go",
		ContentHash: storeBlob(t, srv, draftContent),
		ParentSeq:   op1.ID,
		Metadata:    map[string]any{"base_hash": baseHash},
	})
	srv.AddVersion("draft", op3.ID, "draft change", []uint64{op3.ID})

	// Create a view with the draft overlay.
	srv.CreateView(&types.View{
		ID: "v-draft", Owner: "c",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "draft", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-draft")
	if err != nil {
		t.Fatal(err)
	}

	// Find the shared.go entry.
	var entry *types.FileEntry
	for i := range ft.Entries {
		if ft.Entries[i].Path == "shared.go" {
			entry = &ft.Entries[i]
			break
		}
	}
	if entry == nil {
		t.Fatal("shared.go not found in tree")
	}

	// Read the content — it should contain the clean merge of both changes.
	content, err := srv.Blobs.Get(entry.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	contentStr := string(content)

	// The clean merge should have BOTH changes applied.
	if !strings.Contains(contentStr, "LANDED CHANGE") {
		t.Fatalf("missing landed change in:\n%s", contentStr)
	}
	if !strings.Contains(contentStr, "DRAFT CHANGE") {
		t.Fatalf("missing draft change in:\n%s", contentStr)
	}
}

func TestConflictDetectionRealConflict(t *testing.T) {
	srv := newTestServer(t)

	base := "line1\nline2\nline3\n"
	baseHash := storeBlob(t, srv, base)

	// Land base.
	srv.CreateChange("base", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "file.go",
		ContentHash: baseHash, ParentSeq: 0,
	})
	srv.AddVersion("base", op1.ID, "base", []uint64{op1.ID})
	srv.LandChange("base")

	// Land a change that modifies line 2.
	srv.CreateChange("landed", "Landed", "b", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "b", ChangeID: "landed", Version: 1,
		OpType: types.OpFileModify, Path: "file.go",
		ContentHash: storeBlob(t, srv, "line1\nLANDED VERSION\nline3\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("landed", op2.ID, "landed", []uint64{op2.ID})
	srv.LandChange("landed")

	// Draft also modifies line 2 — conflict!
	srv.CreateChange("draft", "Draft", "c", "main", nil)
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "c", ChangeID: "draft", Version: 1,
		OpType: types.OpFileModify, Path: "file.go",
		ContentHash: storeBlob(t, srv, "line1\nDRAFT VERSION\nline3\n"),
		ParentSeq:   op1.ID,
		Metadata:    map[string]any{"base_hash": baseHash},
	})
	srv.AddVersion("draft", op3.ID, "draft", []uint64{op3.ID})

	srv.CreateView(&types.View{
		ID: "v-conflict", Owner: "c",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "draft", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyWarn,
	})

	ft, err := srv.MaterializeView("v-conflict")
	if err != nil {
		t.Fatal(err)
	}

	var entry *types.FileEntry
	for i := range ft.Entries {
		if ft.Entries[i].Path == "file.go" {
			entry = &ft.Entries[i]
			break
		}
	}
	if entry == nil {
		t.Fatal("file.go not found")
	}

	// The entry should have conflict markers.
	if !entry.IsConflict {
		t.Fatal("expected conflict flag to be set")
	}

	content, _ := srv.Blobs.Get(entry.ContentHash)
	contentStr := string(content)
	if !strings.Contains(contentStr, "<<<<<<<") {
		t.Fatalf("expected conflict markers in:\n%s", contentStr)
	}
	if !strings.Contains(contentStr, "LANDED VERSION") {
		t.Fatalf("missing landed version in conflict:\n%s", contentStr)
	}
	if !strings.Contains(contentStr, "DRAFT VERSION") {
		t.Fatalf("missing draft version in conflict:\n%s", contentStr)
	}
}

func TestConflictPolicyManual(t *testing.T) {
	srv := newTestServer(t)

	base := "line1\nline2\n"
	baseHash := storeBlob(t, srv, base)

	srv.CreateChange("base", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: baseHash, ParentSeq: 0,
	})
	srv.AddVersion("base", op1.ID, "base", []uint64{op1.ID})
	srv.LandChange("base")

	srv.CreateChange("landed", "Landed", "b", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "b", ChangeID: "landed", Version: 1,
		OpType: types.OpFileModify, Path: "f.go",
		ContentHash: storeBlob(t, srv, "line1\nX\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("landed", op2.ID, "landed", []uint64{op2.ID})
	srv.LandChange("landed")

	srv.CreateChange("draft", "Draft", "c", "main", nil)
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "c", ChangeID: "draft", Version: 1,
		OpType: types.OpFileModify, Path: "f.go",
		ContentHash: storeBlob(t, srv, "line1\nY\n"),
		ParentSeq:   op1.ID,
		Metadata:    map[string]any{"base_hash": baseHash},
	})
	srv.AddVersion("draft", op3.ID, "draft", []uint64{op3.ID})

	srv.CreateView(&types.View{
		ID: "v-manual", Owner: "c",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "draft", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyManual,
	})

	_, err := srv.MaterializeView("v-manual")
	if err == nil {
		t.Fatal("expected error for manual conflict policy")
	}
	if !strings.Contains(err.Error(), "manual resolution") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestConflictPolicyLastWrite(t *testing.T) {
	srv := newTestServer(t)

	base := "original\n"
	baseHash := storeBlob(t, srv, base)

	srv.CreateChange("base", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "base", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: baseHash, ParentSeq: 0,
	})
	srv.AddVersion("base", op1.ID, "base", []uint64{op1.ID})
	srv.LandChange("base")

	srv.CreateChange("landed", "Landed", "b", "main", nil)
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "b", ChangeID: "landed", Version: 1,
		OpType: types.OpFileModify, Path: "f.go",
		ContentHash: storeBlob(t, srv, "landed version\n"),
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("landed", op2.ID, "landed", []uint64{op2.ID})
	srv.LandChange("landed")

	srv.CreateChange("draft", "Draft", "c", "main", nil)
	draftHash := storeBlob(t, srv, "draft version\n")
	op3, _ := srv.AppendOp(&types.Operation{
		AgentID: "c", ChangeID: "draft", Version: 1,
		OpType: types.OpFileModify, Path: "f.go",
		ContentHash: draftHash,
		ParentSeq:   op1.ID,
	})
	srv.AddVersion("draft", op3.ID, "draft", []uint64{op3.ID})

	srv.CreateView(&types.View{
		ID: "v-lw", Owner: "c",
		Base: types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays: []types.Overlay{
			{ChangeID: "draft", Version: 1},
		},
		ConflictPolicy: types.ConflictPolicyLastWrite,
	})

	content, err := srv.ReadFile("v-lw", "f.go")
	if err != nil {
		t.Fatal(err)
	}
	// Last write (the overlay) wins.
	if string(content) != "draft version\n" {
		t.Fatalf("content: got %q, want %q", content, "draft version\n")
	}
}
