package log

import (
	"path/filepath"
	"testing"

	"github.com/re-cinq/patchwork/pkg/types"
)

func newTestLog(t *testing.T) *OpLog {
	t.Helper()
	dir := t.TempDir()
	l, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestAppendAndGet(t *testing.T) {
	l := newTestLog(t)

	op := &types.Operation{
		AgentID:     "agent-1",
		ChangeID:    "ch-001",
		Version:     1,
		OpType:      types.OpFileCreate,
		Path:        "src/main.go",
		ContentHash: "abc123",
		ParentSeq:   0,
	}

	appended, err := l.Append(op)
	if err != nil {
		t.Fatal(err)
	}
	if appended.ID == 0 {
		t.Fatal("expected non-zero sequence number")
	}
	if appended.AgentID != "agent-1" {
		t.Fatalf("agent_id: got %q, want %q", appended.AgentID, "agent-1")
	}

	got, err := l.Get(appended.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "src/main.go" {
		t.Fatalf("path: got %q, want %q", got.Path, "src/main.go")
	}
	if got.OpType != types.OpFileCreate {
		t.Fatalf("op_type: got %q, want %q", got.OpType, types.OpFileCreate)
	}
}

func TestHead(t *testing.T) {
	l := newTestLog(t)

	head, err := l.Head()
	if err != nil {
		t.Fatal(err)
	}
	if head != 0 {
		t.Fatalf("empty log head: got %d, want 0", head)
	}

	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
		Path: "f1", ContentHash: "h1", ParentSeq: 0,
	})
	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
		Path: "f2", ContentHash: "h2", ParentSeq: 1,
	})

	head, err = l.Head()
	if err != nil {
		t.Fatal(err)
	}
	if head != 2 {
		t.Fatalf("head: got %d, want 2", head)
	}
}

func TestGetRange(t *testing.T) {
	l := newTestLog(t)

	for i := 0; i < 5; i++ {
		l.Append(&types.Operation{
			AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
			Path: "file" + string(rune('0'+i)), ContentHash: "h", ParentSeq: 0,
		})
	}

	ops, err := l.GetRange(2, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 3 {
		t.Fatalf("got %d ops, want 3", len(ops))
	}
	if ops[0].ID != 2 || ops[2].ID != 4 {
		t.Fatalf("range: first=%d last=%d, want 2..4", ops[0].ID, ops[2].ID)
	}
}

func TestGetSince(t *testing.T) {
	l := newTestLog(t)

	for i := 0; i < 5; i++ {
		l.Append(&types.Operation{
			AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
			Path: "file" + string(rune('0'+i)), ContentHash: "h", ParentSeq: 0,
		})
	}

	ops, err := l.GetSince(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 2 {
		t.Fatalf("got %d ops, want 2", len(ops))
	}
}

func TestGetByChange(t *testing.T) {
	l := newTestLog(t)

	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1, OpType: types.OpFileCreate,
		Path: "f1", ContentHash: "h", ParentSeq: 0,
	})
	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-2", Version: 1, OpType: types.OpFileCreate,
		Path: "f2", ContentHash: "h", ParentSeq: 0,
	})
	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1, OpType: types.OpFileModify,
		Path: "f1", ContentHash: "h2", ParentSeq: 1,
	})

	ops, err := l.GetByChange("ch-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 2 {
		t.Fatalf("got %d ops, want 2", len(ops))
	}
}

func TestGetByPath(t *testing.T) {
	l := newTestLog(t)

	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
		Path: "src/main.go", ContentHash: "h", ParentSeq: 0,
	})
	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
		Path: "src/util.go", ContentHash: "h", ParentSeq: 0,
	})
	l.Append(&types.Operation{
		AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileModify,
		Path: "src/main.go", ContentHash: "h2", ParentSeq: 1,
	})

	ops, err := l.GetByPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 2 {
		t.Fatalf("got %d ops, want 2", len(ops))
	}
}

func TestSnapshotCreateAndGet(t *testing.T) {
	l := newTestLog(t)
	l.InitSnapshots()

	tree := map[string]string{
		"main.go": "hash1",
		"util.go": "hash2",
	}

	snap, err := l.CreateSnapshot(10, tree)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Seq != 10 {
		t.Fatalf("seq: got %d, want 10", snap.Seq)
	}
	if len(snap.Tree) != 2 {
		t.Fatalf("tree size: got %d, want 2", len(snap.Tree))
	}

	// Retrieve the snapshot.
	got, err := l.GetLatestSnapshot(15)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("expected snapshot")
	}
	if got.Seq != 10 {
		t.Fatalf("got seq: %d, want 10", got.Seq)
	}
	if got.Tree["main.go"] != "hash1" {
		t.Fatalf("tree: got %q for main.go", got.Tree["main.go"])
	}

	// No snapshot before seq 5.
	got, err = l.GetLatestSnapshot(5)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatal("expected no snapshot before seq 5")
	}
}

func TestSnapshotMultipleAndPrune(t *testing.T) {
	l := newTestLog(t)
	l.InitSnapshots()

	for _, seq := range []uint64{10, 20, 30, 40, 50} {
		l.CreateSnapshot(seq, map[string]string{"f.go": "h" + string(rune('0'+seq/10))})
	}

	snaps, err := l.ListSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 5 {
		t.Fatalf("snapshots: got %d, want 5", len(snaps))
	}

	// Prune to keep 2.
	n, err := l.PruneSnapshots(2)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("pruned: got %d, want 3", n)
	}

	snaps, err = l.ListSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 2 {
		t.Fatalf("after prune: got %d, want 2", len(snaps))
	}
	// Should keep the most recent (50, 40).
	if snaps[0].Seq != 50 {
		t.Fatalf("first: got seq %d, want 50", snaps[0].Seq)
	}
}

func TestSnapshotGetLatestBefore(t *testing.T) {
	l := newTestLog(t)
	l.InitSnapshots()

	l.CreateSnapshot(10, map[string]string{"a": "1"})
	l.CreateSnapshot(20, map[string]string{"a": "1", "b": "2"})
	l.CreateSnapshot(30, map[string]string{"a": "1", "b": "2", "c": "3"})

	// Get latest snapshot before seq 25.
	got, err := l.GetLatestSnapshot(25)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != 20 {
		t.Fatalf("seq: got %d, want 20", got.Seq)
	}
	if len(got.Tree) != 2 {
		t.Fatalf("tree size: got %d, want 2", len(got.Tree))
	}
}

func TestMetadataRoundtrip(t *testing.T) {
	l := newTestLog(t)

	op := &types.Operation{
		AgentID: "a", ChangeID: "c", Version: 1, OpType: types.OpFileCreate,
		Path: "f", ContentHash: "h", ParentSeq: 0,
		Metadata: map[string]any{
			"agent": map[string]any{
				"name":  "security-reviewer",
				"model": "claude-opus-4-6",
			},
			"cost_usd": 0.04,
		},
	}

	appended, err := l.Append(op)
	if err != nil {
		t.Fatal(err)
	}

	got, err := l.Get(appended.ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.Metadata == nil {
		t.Fatal("expected metadata to be preserved")
	}
	agent, ok := got.Metadata["agent"].(map[string]any)
	if !ok {
		t.Fatal("expected agent metadata to be a map")
	}
	if agent["name"] != "security-reviewer" {
		t.Fatalf("agent.name: got %v, want security-reviewer", agent["name"])
	}
}
