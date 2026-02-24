package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

func newTestAPI(t *testing.T) (*Handler, *server.Server) {
	t.Helper()
	dir := t.TempDir()
	srv, err := server.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return NewHandler(srv), srv
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.NewDecoder(rec.Body).Decode(v); err != nil {
		t.Fatalf("decode json: %v (body: %s)", err, rec.Body.String())
	}
}

func TestAPIStatus(t *testing.T) {
	h, _ := newTestAPI(t)

	rec := doJSON(t, h, "GET", "/api/status", nil)
	if rec.Code != 200 {
		t.Fatalf("status: %d, body: %s", rec.Code, rec.Body.String())
	}

	var status map[string]any
	decodeJSON(t, rec, &status)
	if status["root"] == nil {
		t.Fatal("expected root in status")
	}
}

func TestAPIChangeLifecycle(t *testing.T) {
	h, _ := newTestAPI(t)

	// Create a change.
	rec := doJSON(t, h, "POST", "/api/changes", createChangeRequest{
		ID:     "ch-1",
		Title:  "My feature",
		Author: "agent-1",
		Target: "main",
	})
	if rec.Code != 201 {
		t.Fatalf("create change: %d, body: %s", rec.Code, rec.Body.String())
	}

	var ch types.Change
	decodeJSON(t, rec, &ch)
	if ch.ID != "ch-1" {
		t.Fatalf("change id: got %q", ch.ID)
	}
	if ch.Status != types.ChangeStatusDraft {
		t.Fatalf("status: got %q", ch.Status)
	}

	// Get the change.
	rec = doJSON(t, h, "GET", "/api/changes/ch-1", nil)
	if rec.Code != 200 {
		t.Fatalf("get change: %d", rec.Code)
	}

	// List changes.
	rec = doJSON(t, h, "GET", "/api/changes", nil)
	if rec.Code != 200 {
		t.Fatalf("list changes: %d", rec.Code)
	}
	var changes []*types.Change
	decodeJSON(t, rec, &changes)
	if len(changes) != 1 {
		t.Fatalf("changes: got %d, want 1", len(changes))
	}

	// Update status.
	rec = doJSON(t, h, "PATCH", "/api/changes/ch-1/status", updateStatusRequest{
		Status: types.ChangeStatusReady,
	})
	if rec.Code != 200 {
		t.Fatalf("update status: %d, body: %s", rec.Code, rec.Body.String())
	}
	decodeJSON(t, rec, &ch)
	if ch.Status != types.ChangeStatusReady {
		t.Fatalf("status: got %q, want ready", ch.Status)
	}
}

func TestAPIOperationFlow(t *testing.T) {
	h, srv := newTestAPI(t)

	// Create a change first.
	doJSON(t, h, "POST", "/api/changes", createChangeRequest{
		ID: "ch-1", Title: "Test", Author: "a", Target: "main",
	})

	// Store a blob.
	content := []byte("package main\n")
	req := httptest.NewRequest("POST", "/api/blobs", bytes.NewReader(content))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("put blob: %d", rec.Code)
	}
	var blobResp map[string]string
	decodeJSON(t, rec, &blobResp)
	hash := blobResp["hash"]

	// Append an operation.
	rec = doJSON(t, h, "POST", "/api/ops", types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "main.go",
		ContentHash: hash, ParentSeq: 0,
	})
	if rec.Code != 201 {
		t.Fatalf("append op: %d, body: %s", rec.Code, rec.Body.String())
	}

	var op types.Operation
	decodeJSON(t, rec, &op)
	if op.ID == 0 {
		t.Fatal("expected non-zero op ID")
	}

	// Get head.
	rec = doJSON(t, h, "GET", "/api/head", nil)
	if rec.Code != 200 {
		t.Fatalf("head: %d", rec.Code)
	}
	var headResp map[string]uint64
	decodeJSON(t, rec, &headResp)
	if headResp["head"] != 1 {
		t.Fatalf("head: got %d, want 1", headResp["head"])
	}

	// Get the operation.
	rec = doJSON(t, h, "GET", "/api/ops/1", nil)
	if rec.Code != 200 {
		t.Fatalf("get op: %d", rec.Code)
	}

	// Add version and land.
	rec = doJSON(t, h, "POST", "/api/changes/ch-1/versions", addVersionRequest{
		BaseSeq: op.ID, Message: "initial", Operations: []uint64{op.ID},
	})
	if rec.Code != 201 {
		t.Fatalf("add version: %d, body: %s", rec.Code, rec.Body.String())
	}

	doJSON(t, h, "PATCH", "/api/changes/ch-1/status", updateStatusRequest{
		Status: types.ChangeStatusLanded,
	})

	// Get blob back.
	req = httptest.NewRequest("GET", "/api/blobs/"+hash, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("get blob: %d", rec.Code)
	}
	gotContent, _ := io.ReadAll(rec.Body)
	if string(gotContent) != string(content) {
		t.Fatalf("blob content: got %q", gotContent)
	}

	_ = srv // keep srv alive
}

func TestAPIViewOperations(t *testing.T) {
	h, srv := newTestAPI(t)

	// Set up landed content.
	srv.CreateChange("ch-1", "Base", "a", "main", nil)
	hash, _ := srv.Blobs.Put([]byte("hello world"))
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "hello.txt",
		ContentHash: hash, ParentSeq: 0,
	})
	srv.AddVersion("ch-1", op.ID, "add hello", []uint64{op.ID})
	srv.LandChange("ch-1")

	// Create a view via API.
	rec := doJSON(t, h, "POST", "/api/views", types.View{
		ID: "v-1", Owner: "test",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyWarn,
	})
	if rec.Code != 201 {
		t.Fatalf("create view: %d, body: %s", rec.Code, rec.Body.String())
	}

	// Materialize view.
	rec = doJSON(t, h, "GET", "/api/views/v-1/tree", nil)
	if rec.Code != 200 {
		t.Fatalf("materialize: %d, body: %s", rec.Code, rec.Body.String())
	}
	var ft types.FileTree
	decodeJSON(t, rec, &ft)
	if len(ft.Entries) != 1 {
		t.Fatalf("entries: got %d, want 1", len(ft.Entries))
	}

	// Read file via view API.
	req := httptest.NewRequest("GET", "/api/views/v-1/files/hello.txt", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("read file: %d", rec.Code)
	}
	if rec.Body.String() != "hello world" {
		t.Fatalf("file content: got %q", rec.Body.String())
	}

	// List views.
	rec = doJSON(t, h, "GET", "/api/views", nil)
	if rec.Code != 200 {
		t.Fatalf("list views: %d", rec.Code)
	}

	// Delete view.
	rec = doJSON(t, h, "DELETE", "/api/views/v-1", nil)
	if rec.Code != 204 {
		t.Fatalf("delete view: %d", rec.Code)
	}
}

func TestAPIQueueSubmit(t *testing.T) {
	h, srv := newTestAPI(t)

	srv.CreateChange("ch-1", "Feature", "a", "main", nil)
	hash, _ := srv.Blobs.Put([]byte("package f"))
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: hash, ParentSeq: 0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	// Submit to queue.
	rec := doJSON(t, h, "POST", "/api/queue", submitRequest{ChangeID: "ch-1"})
	if rec.Code != 201 {
		t.Fatalf("submit: %d, body: %s", rec.Code, rec.Body.String())
	}

	// Check queue status.
	rec = doJSON(t, h, "GET", "/api/queue", nil)
	if rec.Code != 200 {
		t.Fatalf("queue status: %d", rec.Code)
	}
	var entries []*types.QueueEntry
	decodeJSON(t, rec, &entries)
	if len(entries) != 1 {
		t.Fatalf("queue: got %d, want 1", len(entries))
	}
}

func TestAPICORS(t *testing.T) {
	h, _ := newTestAPI(t)

	req := httptest.NewRequest("OPTIONS", "/api/status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("options: %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("missing CORS header")
	}
}

func TestAPINotFound(t *testing.T) {
	h, _ := newTestAPI(t)

	rec := doJSON(t, h, "GET", "/api/changes/nonexistent", nil)
	if rec.Code != 404 {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
}

func TestAPIMetadataUpdate(t *testing.T) {
	h, _ := newTestAPI(t)

	doJSON(t, h, "POST", "/api/changes", createChangeRequest{
		ID: "ch-1", Title: "Test", Author: "a", Target: "main",
	})

	rec := doJSON(t, h, "PATCH", "/api/changes/ch-1/metadata", map[string]any{
		"agent": "security-bot",
		"cost":  0.03,
	})
	if rec.Code != 200 {
		t.Fatalf("update metadata: %d, body: %s", rec.Code, rec.Body.String())
	}

	var ch types.Change
	decodeJSON(t, rec, &ch)
	if ch.Metadata["agent"] != "security-bot" {
		t.Fatalf("metadata.agent: got %v", ch.Metadata["agent"])
	}
}
