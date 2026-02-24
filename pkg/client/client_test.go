package client

import (
	"net/http/httptest"
	"testing"

	"github.com/re-cinq/patchwork/pkg/api"
	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

func newTestClient(t *testing.T) *Client {
	t.Helper()
	dir := t.TempDir()
	srv, err := server.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })

	handler := api.NewHandler(srv)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	return New(ts.URL)
}

func TestClientStatus(t *testing.T) {
	c := newTestClient(t)

	status, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status["root"] == nil {
		t.Fatal("expected root in status")
	}
}

func TestClientEndToEnd(t *testing.T) {
	c := newTestClient(t)

	// 1. Create a change.
	ch, err := c.CreateChange("auth-feature", "Add auth", "agent-1", "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch.ID != "auth-feature" {
		t.Fatalf("change id: got %q", ch.ID)
	}

	// 2. Store a blob.
	hash, err := c.PutBlob([]byte("package auth\n"))
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		t.Fatal("expected non-empty hash")
	}

	// 3. Append an operation.
	op, err := c.AppendOp(&types.Operation{
		AgentID: "agent-1", ChangeID: "auth-feature", Version: 1,
		OpType: types.OpFileCreate, Path: "auth.go",
		ContentHash: hash, ParentSeq: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if op.ID == 0 {
		t.Fatal("expected non-zero op ID")
	}

	// 4. Get head.
	head, err := c.Head()
	if err != nil {
		t.Fatal(err)
	}
	if head != 1 {
		t.Fatalf("head: got %d, want 1", head)
	}

	// 5. Add version.
	v, err := c.AddVersion("auth-feature", op.ID, "initial", []uint64{op.ID})
	if err != nil {
		t.Fatal(err)
	}
	if v.Number != 1 {
		t.Fatalf("version: got %d, want 1", v.Number)
	}

	// 6. Land the change.
	ch, err = c.UpdateChangeStatus("auth-feature", types.ChangeStatusLanded)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Status != types.ChangeStatusLanded {
		t.Fatalf("status: got %q", ch.Status)
	}

	// 7. Create a view and materialize.
	err = c.CreateView(&types.View{
		ID: "v-1", Owner: "test",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})
	if err != nil {
		t.Fatal(err)
	}

	ft, err := c.MaterializeView("v-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 1 {
		t.Fatalf("entries: got %d, want 1", len(ft.Entries))
	}

	// 8. Read file.
	content, err := c.ReadFile("v-1", "auth.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "package auth\n" {
		t.Fatalf("content: got %q", content)
	}

	// 9. Get blob back.
	blob, err := c.GetBlob(hash)
	if err != nil {
		t.Fatal(err)
	}
	if string(blob) != "package auth\n" {
		t.Fatalf("blob: got %q", blob)
	}

	// 10. List changes.
	changes, err := c.ListChanges("")
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes: got %d", len(changes))
	}

	// 11. Get change.
	ch, err = c.GetChange("auth-feature")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Title != "Add auth" {
		t.Fatalf("title: got %q", ch.Title)
	}

	// 12. Delete view.
	if err := c.DeleteView("v-1"); err != nil {
		t.Fatal(err)
	}

	// 13. Update metadata.
	ch, err = c.UpdateMetadata("auth-feature", map[string]any{
		"cost_usd": 0.04,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestClientListOps(t *testing.T) {
	c := newTestClient(t)

	c.CreateChange("ch-1", "Test", "a", "main", nil)
	hash, _ := c.PutBlob([]byte("hello"))
	c.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: hash, ParentSeq: 0,
	})

	ops, err := c.ListOps()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("ops: got %d, want 1", len(ops))
	}

	ops, err = c.ListOpsSince(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("ops since 0: got %d", len(ops))
	}
}

func TestClientQueueSubmit(t *testing.T) {
	c := newTestClient(t)

	c.CreateChange("ch-1", "Feature", "a", "main", nil)
	hash, _ := c.PutBlob([]byte("package f"))
	op, _ := c.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: hash, ParentSeq: 0,
	})
	c.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	entry, err := c.Submit("ch-1")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Position != 0 {
		t.Fatalf("position: got %d", entry.Position)
	}

	entries, err := c.QueueStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("queue: got %d", len(entries))
	}
}

func TestClientNotFound(t *testing.T) {
	c := newTestClient(t)

	_, err := c.GetChange("nonexistent")
	if err == nil {
		t.Fatal("expected error")
	}
}
