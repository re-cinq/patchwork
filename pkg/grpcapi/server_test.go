package grpcapi

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/re-cinq/patchwork/gen/patchwork/v1"
	"github.com/re-cinq/patchwork/pkg/server"
)

func startTestServer(t *testing.T) (pb.PatchworkServiceClient, *server.Server) {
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
	grpcSrv := New(srv)
	grpcSrv.Register(gs)

	go gs.Serve(lis)

	conn, err := grpc.NewClient(lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		conn.Close()
		gs.GracefulStop()
		srv.Close()
	})

	return pb.NewPatchworkServiceClient(conn), srv
}

func TestGetStatus(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()
	resp, err := client.GetStatus(ctx, &pb.GetStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if resp.Root == "" {
		t.Fatal("expected root in status")
	}
	if resp.Head != 0 {
		t.Fatalf("expected head 0, got %d", resp.Head)
	}
}

func TestGetHead(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()
	resp, err := client.GetHead(ctx, &pb.GetHeadRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Head != 0 {
		t.Fatalf("expected head 0, got %d", resp.Head)
	}
}

func TestCreateAndGetChange(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// Create a change.
	ch, err := client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id:     "test-change",
		Title:  "Test Change",
		Author: "agent-1",
		Target: "main",
	})
	if err != nil {
		t.Fatal(err)
	}

	if ch.Id != "test-change" {
		t.Fatalf("expected id test-change, got %q", ch.Id)
	}
	if ch.Status != pb.ChangeStatus_CHANGE_STATUS_DRAFT {
		t.Fatalf("expected draft, got %v", ch.Status)
	}

	// Get the change back.
	got, err := client.GetChange(ctx, &pb.GetChangeRequest{Id: "test-change"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Test Change" {
		t.Fatalf("expected title 'Test Change', got %q", got.Title)
	}
}

func TestListChanges(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// Create two changes.
	client.CreateChange(ctx, &pb.CreateChangeRequest{Id: "ch-1", Title: "A", Author: "a", Target: "main"})
	client.CreateChange(ctx, &pb.CreateChangeRequest{Id: "ch-2", Title: "B", Author: "b", Target: "main"})

	resp, err := client.ListChanges(ctx, &pb.ListChangesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Changes) != 2 {
		t.Fatalf("expected 2 changes, got %d", len(resp.Changes))
	}
}

func TestAppendAndGetOperation(t *testing.T) {
	client, srv := startTestServer(t)

	ctx := context.Background()

	// Create a change first.
	client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id:     "ch-ops",
		Title:  "Ops Test",
		Author: "agent-1",
		Target: "main",
	})

	// Store a blob.
	blobResp, err := client.PutBlob(ctx, &pb.PutBlobRequest{Content: []byte("hello world")})
	if err != nil {
		t.Fatal(err)
	}

	// Append an operation.
	op, err := client.AppendOperation(ctx, &pb.AppendOperationRequest{
		Operation: &pb.Operation{
			AgentId:     "agent-1",
			ChangeId:    "ch-ops",
			Version:     1,
			OpType:      pb.OpType_OP_TYPE_CREATE,
			Path:        "test.txt",
			ContentHash: blobResp.Hash,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if op.Id == 0 {
		t.Fatal("expected non-zero op id")
	}
	if op.Path != "test.txt" {
		t.Fatalf("expected path test.txt, got %q", op.Path)
	}

	// Get the operation back.
	got, err := client.GetOperation(ctx, &pb.GetOperationRequest{Seq: op.Id})
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "test.txt" {
		t.Fatalf("expected path test.txt, got %q", got.Path)
	}

	// Verify head advanced.
	head, _ := srv.Head()
	if head != op.Id {
		t.Fatalf("expected head %d, got %d", op.Id, head)
	}
}

func TestBlobPutAndGet(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()
	content := []byte("content-addressed storage works!")

	putResp, err := client.PutBlob(ctx, &pb.PutBlobRequest{Content: content})
	if err != nil {
		t.Fatal(err)
	}
	if putResp.Hash == "" {
		t.Fatal("expected non-empty hash")
	}

	getResp, err := client.GetBlob(ctx, &pb.GetBlobRequest{Hash: putResp.Hash})
	if err != nil {
		t.Fatal(err)
	}
	if string(getResp.Content) != string(content) {
		t.Fatalf("content mismatch: got %q", string(getResp.Content))
	}
}

func TestViewCreateAndMaterialize(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// Create a change.
	client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id:     "ch-view",
		Title:  "View Test",
		Author: "agent-1",
		Target: "main",
	})

	// Store blob + append op.
	blob, _ := client.PutBlob(ctx, &pb.PutBlobRequest{Content: []byte("file content")})
	client.AppendOperation(ctx, &pb.AppendOperationRequest{
		Operation: &pb.Operation{
			AgentId:     "agent-1",
			ChangeId:    "ch-view",
			Version:     1,
			OpType:      pb.OpType_OP_TYPE_CREATE,
			Path:        "readme.md",
			ContentHash: blob.Hash,
		},
	})

	// Create a view.
	_, err := client.CreateView(ctx, &pb.CreateViewRequest{
		View: &pb.View{
			Id:    "v-test",
			Owner: "agent-1",
			Base: &pb.ViewBase{
				Type: pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_LATEST,
			},
			Overlays: []*pb.Overlay{
				{ChangeId: "ch-view", Version: 1},
			},
			ConflictPolicy: pb.ConflictPolicy_CONFLICT_POLICY_WARN,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Materialize.
	ft, err := client.MaterializeView(ctx, &pb.MaterializeViewRequest{Id: "v-test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(ft.Entries))
	}
	if ft.Entries[0].Path != "readme.md" {
		t.Fatalf("expected readme.md, got %q", ft.Entries[0].Path)
	}

	// Read file.
	fileResp, err := client.ReadFile(ctx, &pb.ReadFileRequest{ViewId: "v-test", Path: "readme.md"})
	if err != nil {
		t.Fatal(err)
	}
	if string(fileResp.Content) != "file content" {
		t.Fatalf("expected 'file content', got %q", string(fileResp.Content))
	}
}

func TestUpdateChangeStatus(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()
	client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id:     "ch-status",
		Title:  "Status Test",
		Author: "a",
		Target: "main",
	})

	ch, err := client.UpdateChangeStatus(ctx, &pb.UpdateChangeStatusRequest{
		Id:     "ch-status",
		Status: pb.ChangeStatus_CHANGE_STATUS_READY,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Status != pb.ChangeStatus_CHANGE_STATUS_READY {
		t.Fatalf("expected ready, got %v", ch.Status)
	}
}

func TestAddVersion(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()
	client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id: "ch-ver", Title: "Version Test", Author: "a", Target: "main",
	})

	blob, _ := client.PutBlob(ctx, &pb.PutBlobRequest{Content: []byte("data")})
	op, _ := client.AppendOperation(ctx, &pb.AppendOperationRequest{
		Operation: &pb.Operation{
			AgentId:     "a",
			ChangeId:    "ch-ver",
			Version:     1,
			OpType:      pb.OpType_OP_TYPE_CREATE,
			Path:        "file.txt",
			ContentHash: blob.Hash,
		},
	})

	ver, err := client.AddVersion(ctx, &pb.AddVersionRequest{
		ChangeId:   "ch-ver",
		BaseSeq:    op.Id,
		Message:    "v1 ready",
		Operations: []uint64{op.Id},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ver.Number != 1 {
		t.Fatalf("expected version 1, got %d", ver.Number)
	}
	if ver.Message != "v1 ready" {
		t.Fatalf("expected message 'v1 ready', got %q", ver.Message)
	}
}

func TestQueueSubmitAndStatus(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// Create change with version.
	client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id: "ch-q", Title: "Queue Test", Author: "a", Target: "main",
	})
	blob, _ := client.PutBlob(ctx, &pb.PutBlobRequest{Content: []byte("q")})
	op, _ := client.AppendOperation(ctx, &pb.AppendOperationRequest{
		Operation: &pb.Operation{
			AgentId: "a", ChangeId: "ch-q", Version: 1,
			OpType: pb.OpType_OP_TYPE_CREATE, Path: "q.txt", ContentHash: blob.Hash,
		},
	})
	client.AddVersion(ctx, &pb.AddVersionRequest{
		ChangeId: "ch-q", BaseSeq: op.Id, Message: "v1", Operations: []uint64{op.Id},
	})

	// Submit to queue.
	entry, err := client.Submit(ctx, &pb.SubmitRequest{ChangeId: "ch-q"})
	if err != nil {
		t.Fatal(err)
	}
	if entry.ChangeId != "ch-q" {
		t.Fatalf("expected ch-q, got %q", entry.ChangeId)
	}

	// Check queue status.
	status, err := client.GetQueueStatus(ctx, &pb.GetQueueStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(status.Entries))
	}
}

func TestStreamEvents(t *testing.T) {
	client, srv := startTestServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Start streaming events.
	stream, err := client.StreamEvents(ctx, &pb.StreamEventsRequest{
		Types: []pb.EventType{pb.EventType_EVENT_TYPE_CHANGE_LANDED},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create and land a change.
	go func() {
		time.Sleep(100 * time.Millisecond) // Let stream connect.
		srv.CreateChange("ch-event", "Event Test", "agent-1", "main", nil)
		srv.LandChange("ch-event")
	}()

	// Wait for the event.
	event, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if event.Type != pb.EventType_EVENT_TYPE_CHANGE_LANDED {
		t.Fatalf("expected change_landed event, got %v", event.Type)
	}
}

func TestEndToEnd(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// 1. Create change.
	ch, err := client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id: "e2e-change", Title: "End-to-end", Author: "agent-1", Target: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Status != pb.ChangeStatus_CHANGE_STATUS_DRAFT {
		t.Fatal("expected draft")
	}

	// 2. Store blobs and create files.
	var opIDs []uint64
	for i := 0; i < 3; i++ {
		blob, err := client.PutBlob(ctx, &pb.PutBlobRequest{
			Content: []byte(fmt.Sprintf("content-%d", i)),
		})
		if err != nil {
			t.Fatal(err)
		}

		op, err := client.AppendOperation(ctx, &pb.AppendOperationRequest{
			Operation: &pb.Operation{
				AgentId:     "agent-1",
				ChangeId:    "e2e-change",
				Version:     1,
				OpType:      pb.OpType_OP_TYPE_CREATE,
				Path:        fmt.Sprintf("file-%d.txt", i),
				ContentHash: blob.Hash,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		opIDs = append(opIDs, op.Id)
	}

	// 3. Create version.
	headResp, _ := client.GetHead(ctx, &pb.GetHeadRequest{})
	ver, err := client.AddVersion(ctx, &pb.AddVersionRequest{
		ChangeId:   "e2e-change",
		BaseSeq:    headResp.Head,
		Message:    "initial version",
		Operations: opIDs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ver.Number != 1 {
		t.Fatalf("expected version 1, got %d", ver.Number)
	}

	// 4. Create view and materialize.
	_, err = client.CreateView(ctx, &pb.CreateViewRequest{
		View: &pb.View{
			Id: "e2e-view", Owner: "agent-1",
			Base:           &pb.ViewBase{Type: pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_LATEST},
			Overlays:       []*pb.Overlay{{ChangeId: "e2e-change", Version: 1}},
			ConflictPolicy: pb.ConflictPolicy_CONFLICT_POLICY_WARN,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ft, err := client.MaterializeView(ctx, &pb.MaterializeViewRequest{Id: "e2e-view"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Entries) != 3 {
		t.Fatalf("expected 3 files, got %d", len(ft.Entries))
	}

	// 5. Submit to queue.
	entry, err := client.Submit(ctx, &pb.SubmitRequest{ChangeId: "e2e-change"})
	if err != nil {
		t.Fatal(err)
	}
	if entry.TestStatus != pb.TestStatus_TEST_STATUS_PENDING {
		t.Fatalf("expected pending, got %v", entry.TestStatus)
	}

	// 6. List operations.
	opsResp, err := client.ListOperations(ctx, &pb.ListOperationsRequest{
		ChangeId: "e2e-change",
		Version:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(opsResp.Operations) != 3 {
		t.Fatalf("expected 3 ops, got %d", len(opsResp.Operations))
	}

	// 7. Verify change has version.
	chFinal, _ := client.GetChange(ctx, &pb.GetChangeRequest{Id: "e2e-change"})
	if chFinal.CurrentVersion != 1 {
		t.Fatalf("expected version 1, got %d", chFinal.CurrentVersion)
	}
	if len(chFinal.Versions) != 1 {
		t.Fatalf("expected 1 version, got %d", len(chFinal.Versions))
	}
}

func TestDeleteView(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// Create a change and view.
	client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id: "ch-del", Title: "Del", Author: "a", Target: "main",
	})
	client.CreateView(ctx, &pb.CreateViewRequest{
		View: &pb.View{
			Id: "v-del", Owner: "a",
			Base:           &pb.ViewBase{Type: pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_LATEST},
			Overlays:       []*pb.Overlay{{ChangeId: "ch-del", Version: 0}},
			ConflictPolicy: pb.ConflictPolicy_CONFLICT_POLICY_WARN,
		},
	})

	// Delete.
	_, err := client.DeleteView(ctx, &pb.DeleteViewRequest{Id: "v-del"})
	if err != nil {
		t.Fatal(err)
	}

	// Verify it's gone.
	_, err = client.GetView(ctx, &pb.GetViewRequest{Id: "v-del"})
	if err == nil {
		t.Fatal("expected error for deleted view")
	}
}

func TestListOperations(t *testing.T) {
	client, _ := startTestServer(t)

	ctx := context.Background()

	// Empty initially.
	resp, err := client.ListOperations(ctx, &pb.ListOperationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Operations) != 0 {
		t.Fatalf("expected 0 ops, got %d", len(resp.Operations))
	}
}
