package grpcclient

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"

	pb "github.com/re-cinq/patchwork/gen/patchwork/v1"
	"github.com/re-cinq/patchwork/pkg/grpcapi"
	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

func startTestClient(t *testing.T) (*Client, *server.Server) {
	t.Helper()

	dir := t.TempDir()
	srv, err := server.Init(dir)
	if err != nil {
		t.Fatal(err)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	gs := grpc.NewServer()
	grpcSrv := grpcapi.New(srv)
	grpcSrv.Register(gs)
	go gs.Serve(lis)

	client, err := New(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		client.Close()
		gs.GracefulStop()
		srv.Close()
	})

	return client, srv
}

func TestClientStatus(t *testing.T) {
	c, _ := startTestClient(t)

	status, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status["root"] == nil || status["root"] == "" {
		t.Fatal("expected root in status")
	}
}

func TestClientHead(t *testing.T) {
	c, _ := startTestClient(t)

	head, err := c.Head()
	if err != nil {
		t.Fatal(err)
	}
	if head != 0 {
		t.Fatalf("expected head 0, got %d", head)
	}
}

func TestClientChangeLifecycle(t *testing.T) {
	c, _ := startTestClient(t)

	// Create.
	ch, err := c.CreateChange("test-ch", "Test Change", "agent-1", "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch.ID != "test-ch" {
		t.Fatalf("expected test-ch, got %q", ch.ID)
	}
	if ch.Status != types.ChangeStatusDraft {
		t.Fatalf("expected draft, got %s", ch.Status)
	}

	// Get.
	got, err := c.GetChange("test-ch")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Test Change" {
		t.Fatalf("expected 'Test Change', got %q", got.Title)
	}

	// List.
	changes, err := c.ListChanges("")
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(changes))
	}

	// Update status.
	updated, err := c.UpdateChangeStatus("test-ch", types.ChangeStatusReady)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != types.ChangeStatusReady {
		t.Fatalf("expected ready, got %s", updated.Status)
	}
}

func TestClientBlobRoundTrip(t *testing.T) {
	c, _ := startTestClient(t)

	content := []byte("hello from grpc client")
	hash, err := c.PutBlob(content)
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		t.Fatal("expected non-empty hash")
	}

	got, err := c.GetBlob(hash)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(content) {
		t.Fatalf("expected %q, got %q", string(content), string(got))
	}
}

func TestClientOperationAppend(t *testing.T) {
	c, _ := startTestClient(t)

	// Setup.
	c.CreateChange("ch-op", "Op Test", "a", "main", nil)
	hash, _ := c.PutBlob([]byte("data"))

	op, err := c.AppendOp(&types.Operation{
		AgentID:     "a",
		ChangeID:    "ch-op",
		Version:     1,
		OpType:      types.OpFileCreate,
		Path:        "test.txt",
		ContentHash: hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if op.ID == 0 {
		t.Fatal("expected non-zero op id")
	}
	if op.Path != "test.txt" {
		t.Fatalf("expected test.txt, got %q", op.Path)
	}

	// Get back.
	got, err := c.GetOp(op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "test.txt" {
		t.Fatalf("expected test.txt, got %q", got.Path)
	}

	// List.
	ops, err := c.ListOps()
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("expected 1 op, got %d", len(ops))
	}
}

func TestClientViewAndMaterialize(t *testing.T) {
	c, _ := startTestClient(t)

	// Setup: change + blob + op.
	c.CreateChange("ch-v", "V", "a", "main", nil)
	hash, _ := c.PutBlob([]byte("view content"))
	c.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-v", Version: 1,
		OpType: types.OpFileCreate, Path: "f.txt", ContentHash: hash,
	})

	// Create view.
	v := &types.View{
		ID: "v-client", Owner: "a",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays:       []types.Overlay{{ChangeID: "ch-v", Version: 1}},
		ConflictPolicy: types.ConflictPolicyWarn,
	}
	if err := c.CreateView(v); err != nil {
		t.Fatal(err)
	}

	// Materialize.
	ft, err := c.MaterializeView("v-client")
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(ft.Entries))
	}

	// Read file.
	content, err := c.ReadFile("v-client", "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "view content" {
		t.Fatalf("expected 'view content', got %q", string(content))
	}

	// Delete view.
	if err := c.DeleteView("v-client"); err != nil {
		t.Fatal(err)
	}
}

func TestClientVersionAndSubmit(t *testing.T) {
	c, _ := startTestClient(t)

	c.CreateChange("ch-vs", "VS", "a", "main", nil)
	hash, _ := c.PutBlob([]byte("vs"))
	op, _ := c.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-vs", Version: 1,
		OpType: types.OpFileCreate, Path: "vs.txt", ContentHash: hash,
	})

	ver, err := c.AddVersion("ch-vs", op.ID, "version 1", []uint64{op.ID})
	if err != nil {
		t.Fatal(err)
	}
	if ver.Number != 1 {
		t.Fatalf("expected version 1, got %d", ver.Number)
	}

	// Submit.
	entry, err := c.Submit("ch-vs")
	if err != nil {
		t.Fatal(err)
	}
	if entry.ChangeID != "ch-vs" {
		t.Fatalf("expected ch-vs, got %q", entry.ChangeID)
	}

	// Queue status.
	entries, err := c.QueueStatus()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
}

func TestClientStreamEvents(t *testing.T) {
	c, srv := startTestClient(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := c.StreamEvents(ctx, []types.EventType{types.EventChangeLanded})
	if err != nil {
		t.Fatal(err)
	}

	// Land a change in the background.
	go func() {
		time.Sleep(100 * time.Millisecond)
		srv.CreateChange("ev-ch", "Event", "a", "main", nil)
		srv.LandChange("ev-ch")
	}()

	select {
	case event := <-ch:
		if event.Type != types.EventChangeLanded {
			t.Fatalf("expected change_landed, got %s", event.Type)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for event")
	}
}

// Suppress unused import warnings.
var _ = pb.PatchworkServiceClient(nil)
