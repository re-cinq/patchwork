package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"
)

func TestSubmitQueueEnqueue(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("ch-1", "Feature", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: storeBlob(t, srv, "package f"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	q := srv.SetupQueue(QueueConfig{
		PollInterval: 100 * time.Millisecond,
	})

	entry, err := q.Enqueue("ch-1")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Position != 0 {
		t.Fatalf("position: got %d, want 0", entry.Position)
	}
	if entry.TestStatus != types.TestStatusPending {
		t.Fatalf("status: got %q, want pending", entry.TestStatus)
	}

	status := q.Status()
	if len(status) != 1 {
		t.Fatalf("queue length: got %d, want 1", len(status))
	}
}

func TestSubmitQueueAutoPass(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("ch-1", "Feature", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: storeBlob(t, srv, "package f"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	q := srv.SetupQueue(QueueConfig{
		TestCmd:      "", // empty = auto-pass
		PollInterval: 50 * time.Millisecond,
	})

	q.Enqueue("ch-1")
	q.Start()
	defer q.Stop()

	// Wait for the queue to process.
	time.Sleep(200 * time.Millisecond)

	// Should be landed now.
	ch, _ := srv.GetChange("ch-1")
	if ch.Status != types.ChangeStatusLanded {
		t.Fatalf("status: got %q, want landed", ch.Status)
	}

	// Queue should be empty.
	if len(q.Status()) != 0 {
		t.Fatalf("queue should be empty after landing")
	}
}

func TestSubmitQueueTestFail(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("ch-1", "Feature", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "f.go",
		ContentHash: storeBlob(t, srv, "package f"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	q := srv.SetupQueue(QueueConfig{
		TestCmd:      "exit 1", // always fail
		PollInterval: 50 * time.Millisecond,
	})

	q.Enqueue("ch-1")
	q.Start()
	defer q.Stop()

	time.Sleep(300 * time.Millisecond)

	// Should be back to draft after failure.
	ch, _ := srv.GetChange("ch-1")
	if ch.Status != types.ChangeStatusDraft {
		t.Fatalf("status: got %q, want draft (ejected)", ch.Status)
	}
}

func TestSubmitQueueTestPass(t *testing.T) {
	srv := newTestServer(t)

	srv.CreateChange("ch-1", "Feature", "a", "main", nil)
	op, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "hello.txt",
		ContentHash: storeBlob(t, srv, "hello"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op.ID, "impl", []uint64{op.ID})

	testDir := filepath.Join(t.TempDir(), "testdir")
	os.MkdirAll(testDir, 0o755)

	q := srv.SetupQueue(QueueConfig{
		TestCmd:      "test -f hello.txt", // pass if file exists
		TestDir:      testDir,
		PollInterval: 50 * time.Millisecond,
	})

	q.Enqueue("ch-1")
	q.Start()
	defer q.Stop()

	time.Sleep(500 * time.Millisecond)

	ch, _ := srv.GetChange("ch-1")
	if ch.Status != types.ChangeStatusLanded {
		t.Fatalf("status: got %q, want landed", ch.Status)
	}
}

func TestSubmitQueueSpeculativeParallel(t *testing.T) {
	srv := newTestServer(t)

	for _, id := range []string{"ch-1", "ch-2", "ch-3"} {
		srv.CreateChange(id, "Change "+id, "a", "main", nil)
		op, _ := srv.AppendOp(&types.Operation{
			AgentID: "a", ChangeID: id, Version: 1,
			OpType: types.OpFileCreate, Path: id + ".go",
			ContentHash: storeBlob(t, srv, "package "+id),
			ParentSeq:   0,
		})
		srv.AddVersion(id, op.ID, "impl", []uint64{op.ID})
	}

	q := srv.SetupQueue(QueueConfig{
		TestCmd:        "", // auto-pass
		MaxSpeculative: 3, // speculative parallel
		PollInterval:   50 * time.Millisecond,
	})

	q.Enqueue("ch-1")
	q.Enqueue("ch-2")
	q.Enqueue("ch-3")

	q.Start()
	defer q.Stop()

	time.Sleep(500 * time.Millisecond)

	// All should be landed.
	for _, id := range []string{"ch-1", "ch-2", "ch-3"} {
		ch, _ := srv.GetChange(id)
		if ch.Status != types.ChangeStatusLanded {
			t.Fatalf("%s status: got %q, want landed", id, ch.Status)
		}
	}
}

func TestSubmitQueueDependencyCheck(t *testing.T) {
	srv := newTestServer(t)

	// Create two changes where ch-2 depends on ch-1.
	srv.CreateChange("ch-1", "Base", "a", "main", nil)
	op1, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-1", Version: 1,
		OpType: types.OpFileCreate, Path: "a.go",
		ContentHash: storeBlob(t, srv, "package a"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-1", op1.ID, "impl", []uint64{op1.ID})

	srv.CreateChange("ch-2", "Dependent", "a", "main", []string{"ch-1"})
	op2, _ := srv.AppendOp(&types.Operation{
		AgentID: "a", ChangeID: "ch-2", Version: 1,
		OpType: types.OpFileCreate, Path: "b.go",
		ContentHash: storeBlob(t, srv, "package b"),
		ParentSeq:   0,
	})
	srv.AddVersion("ch-2", op2.ID, "impl", []uint64{op2.ID})

	q := srv.SetupQueue(QueueConfig{
		PollInterval: 50 * time.Millisecond,
	})

	// Trying to enqueue ch-2 before ch-1 is landed should fail.
	_, err := q.Enqueue("ch-2")
	if err == nil {
		t.Fatal("expected error when enqueueing change with unlanded dependency")
	}

	// Land ch-1 first.
	q.Enqueue("ch-1")
	q.Start()
	defer q.Stop()
	time.Sleep(200 * time.Millisecond)

	// Now ch-2 should be enqueueable.
	_, err = q.Enqueue("ch-2")
	if err != nil {
		t.Fatalf("expected ch-2 to be enqueueable after dep landed: %v", err)
	}

	time.Sleep(200 * time.Millisecond)

	ch2, _ := srv.GetChange("ch-2")
	if ch2.Status != types.ChangeStatusLanded {
		t.Fatalf("ch-2 status: got %q, want landed", ch2.Status)
	}
}

func TestSubmitQueueMultipleEntries(t *testing.T) {
	srv := newTestServer(t)

	for _, id := range []string{"ch-1", "ch-2", "ch-3"} {
		srv.CreateChange(id, "Change "+id, "a", "main", nil)
		op, _ := srv.AppendOp(&types.Operation{
			AgentID: "a", ChangeID: id, Version: 1,
			OpType: types.OpFileCreate, Path: id + ".go",
			ContentHash: storeBlob(t, srv, "package "+id),
			ParentSeq:   0,
		})
		srv.AddVersion(id, op.ID, "impl", []uint64{op.ID})
	}

	q := srv.SetupQueue(QueueConfig{
		TestCmd:      "", // auto-pass
		PollInterval: 50 * time.Millisecond,
	})

	q.Enqueue("ch-1")
	q.Enqueue("ch-2")
	q.Enqueue("ch-3")

	if len(q.Status()) != 3 {
		t.Fatalf("queue: got %d, want 3", len(q.Status()))
	}

	q.Start()
	defer q.Stop()

	time.Sleep(500 * time.Millisecond)

	// All should be landed.
	for _, id := range []string{"ch-1", "ch-2", "ch-3"} {
		ch, _ := srv.GetChange(id)
		if ch.Status != types.ChangeStatusLanded {
			t.Fatalf("%s status: got %q, want landed", id, ch.Status)
		}
	}
}
