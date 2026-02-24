package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/re-cinq/patchwork/pkg/events"
	"github.com/re-cinq/patchwork/pkg/types"
)

// SubmitQueue manages the testing and landing of changes.
// It supports speculative parallel testing (Zuul-style): when multiple changes
// are queued, it creates stacked views and tests them in parallel, assuming
// all preceding entries will pass.
type SubmitQueue struct {
	server *Server

	mu              sync.Mutex
	entries         []*types.QueueEntry
	testCmd         string // shell command to run tests
	testDir         string // directory to run tests in
	maxSpeculative  int    // how many entries to test in parallel
	running         bool
	stopCh          chan struct{}
	pollInterval    time.Duration
}

// QueueConfig configures the submit queue.
type QueueConfig struct {
	TestCmd        string        // e.g., "go test ./..."
	TestDir        string        // working directory for tests
	MaxSpeculative int           // max entries to test in parallel (default 1 = linear)
	PollInterval   time.Duration // how often to check the queue
}

// NewSubmitQueue creates a submit queue attached to a server.
func NewSubmitQueue(srv *Server, cfg QueueConfig) *SubmitQueue {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 2 * time.Second
	}
	if cfg.MaxSpeculative == 0 {
		cfg.MaxSpeculative = 1
	}
	return &SubmitQueue{
		server:         srv,
		testCmd:        cfg.TestCmd,
		testDir:        cfg.TestDir,
		maxSpeculative: cfg.MaxSpeculative,
		pollInterval:   cfg.PollInterval,
		stopCh:         make(chan struct{}),
	}
}

// Enqueue adds a change to the submit queue.
func (q *SubmitQueue) Enqueue(changeID string) (*types.QueueEntry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	ch, err := q.server.Changes.Get(changeID)
	if err != nil {
		return nil, err
	}

	if ch.Status != types.ChangeStatusReady && ch.Status != types.ChangeStatusDraft {
		return nil, fmt.Errorf("queue: change %s has status %s, expected ready or draft", changeID, ch.Status)
	}

	// Check dependencies are all landed.
	if len(ch.Dependencies) > 0 {
		for _, depID := range ch.Dependencies {
			dep, err := q.server.Changes.Get(depID)
			if err != nil {
				return nil, fmt.Errorf("queue: dependency %s not found: %w", depID, err)
			}
			if dep.Status != types.ChangeStatusLanded {
				return nil, fmt.Errorf("queue: dependency %s has status %s, must be landed first", depID, dep.Status)
			}
		}
	}

	if err := q.server.Changes.UpdateStatus(changeID, types.ChangeStatusTesting); err != nil {
		return nil, err
	}

	entry := &types.QueueEntry{
		ChangeID:   changeID,
		Version:    ch.CurrentVersion,
		EnteredAt:  time.Now().UTC(),
		TestStatus: types.TestStatusPending,
		Position:   len(q.entries),
	}
	q.entries = append(q.entries, entry)

	return entry, nil
}

// Start begins processing the queue in the background.
func (q *SubmitQueue) Start() {
	q.mu.Lock()
	if q.running {
		q.mu.Unlock()
		return
	}
	q.running = true
	q.mu.Unlock()

	go q.loop()
}

// Stop halts queue processing.
func (q *SubmitQueue) Stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running {
		close(q.stopCh)
		q.running = false
	}
}

// Status returns the current queue entries.
func (q *SubmitQueue) Status() []*types.QueueEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	result := make([]*types.QueueEntry, len(q.entries))
	copy(result, q.entries)
	return result
}

func (q *SubmitQueue) loop() {
	ticker := time.NewTicker(q.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-q.stopCh:
			return
		case <-ticker.C:
			q.processQueue()
		}
	}
}

func (q *SubmitQueue) processQueue() {
	q.mu.Lock()
	if len(q.entries) == 0 {
		q.mu.Unlock()
		return
	}

	// Gather pending entries up to maxSpeculative.
	var pending []*types.QueueEntry
	var pendingIdx []int
	for i, e := range q.entries {
		if e.TestStatus == types.TestStatusPending {
			pending = append(pending, e)
			pendingIdx = append(pendingIdx, i)
			if len(pending) >= q.maxSpeculative {
				break
			}
		}
	}

	if len(pending) == 0 {
		q.mu.Unlock()
		return
	}

	// Mark all as running.
	for _, e := range pending {
		e.TestStatus = types.TestStatusRunning
	}
	q.mu.Unlock()

	if len(pending) == 1 {
		// Linear mode — same as before.
		q.processLinear(pending[0], pendingIdx[0])
	} else {
		// Speculative parallel mode.
		q.processSpeculative(pending, pendingIdx)
	}
}

// processLinear handles a single entry (original behavior).
func (q *SubmitQueue) processLinear(entry *types.QueueEntry, idx int) {
	passed, output := q.runTest(entry, nil)

	q.mu.Lock()
	defer q.mu.Unlock()

	q.handleResult(entry, idx, passed, output)
}

// processSpeculative tests multiple entries in parallel with stacked views.
// Entry N is tested against: main + entries[0..N] (assuming preceding entries pass).
func (q *SubmitQueue) processSpeculative(entries []*types.QueueEntry, indices []int) {
	type result struct {
		idx    int
		passed bool
		output string
	}

	results := make([]result, len(entries))
	var wg sync.WaitGroup

	for i, entry := range entries {
		wg.Add(1)
		go func(i int, entry *types.QueueEntry) {
			defer wg.Done()
			// Build the list of preceding entries for the speculative view.
			preceding := entries[:i]
			passed, output := q.runTest(entry, preceding)
			results[i] = result{idx: i, passed: passed, output: output}
		}(i, entry)
	}
	wg.Wait()

	q.mu.Lock()
	defer q.mu.Unlock()

	// Process results in order. If an entry fails, all subsequent entries
	// that were tested speculatively need to be reset to pending for retesting.
	for i, r := range results {
		if r.passed {
			q.handleResult(entries[i], indices[i]-i, true, r.output)
			// Adjust subsequent indices since we removed an entry.
		} else {
			// This entry failed. Eject it.
			q.handleResult(entries[i], indices[i]-i, false, r.output)

			// Reset all subsequent speculative entries to pending for retesting
			// since they were tested with a now-invalid assumption.
			for j := i + 1; j < len(entries); j++ {
				entries[j].TestStatus = types.TestStatusPending
			}
			break
		}
	}
}

// handleResult processes a test result (must be called with q.mu held).
func (q *SubmitQueue) handleResult(entry *types.QueueEntry, entryIdx int, passed bool, output string) {
	if entryIdx < 0 || entryIdx >= len(q.entries) {
		return
	}

	if passed {
		entry.TestStatus = types.TestStatusPassed

		if err := q.server.Changes.UpdateStatus(entry.ChangeID, types.ChangeStatusLanded); err != nil {
			entry.TestStatus = types.TestStatusFailed
			q.server.Events.PublishAsync(events.TestResultEvent(entry.ChangeID, entry.Version, types.TestResult{
				Status: types.TestStatusFailed,
				Output: fmt.Sprintf("land failed: %v", err),
			}))
			return
		}

		q.server.Events.PublishAsync(events.ChangeLandedEvent(entry.ChangeID, entry.Version))
		q.server.Events.PublishAsync(events.TestResultEvent(entry.ChangeID, entry.Version, types.TestResult{
			Status: types.TestStatusPassed,
			Output: output,
		}))

		q.entries = append(q.entries[:entryIdx], q.entries[entryIdx+1:]...)
		for i := range q.entries {
			q.entries[i].Position = i
		}
	} else {
		entry.TestStatus = types.TestStatusFailed

		q.server.Changes.UpdateStatus(entry.ChangeID, types.ChangeStatusDraft)
		q.server.Events.PublishAsync(events.TestResultEvent(entry.ChangeID, entry.Version, types.TestResult{
			Status: types.TestStatusFailed,
			Output: output,
		}))

		q.entries = append(q.entries[:entryIdx], q.entries[entryIdx+1:]...)
		for i := range q.entries {
			q.entries[i].Position = i
		}
	}
}

// runTest executes the test command for an entry, optionally stacking preceding entries.
func (q *SubmitQueue) runTest(entry *types.QueueEntry, preceding []*types.QueueEntry) (passed bool, output string) {
	if q.testCmd == "" {
		return true, "no test command configured"
	}

	testDir := q.testDir
	if testDir == "" {
		testDir = filepath.Join(os.TempDir(), "patchwork-test-"+entry.ChangeID)
		os.MkdirAll(testDir, 0o755)
		defer os.RemoveAll(testDir)
	}

	// Build a speculative view: main + preceding changes + this change.
	var overlays []types.Overlay
	for _, prev := range preceding {
		overlays = append(overlays, types.Overlay{
			ChangeID: prev.ChangeID,
			Version:  prev.Version,
		})
	}

	ch, err := q.server.Changes.Get(entry.ChangeID)
	if err != nil {
		return false, fmt.Sprintf("get change: %v", err)
	}
	overlays = append(overlays, types.Overlay{
		ChangeID: entry.ChangeID,
		Version:  ch.CurrentVersion,
	})

	v := &types.View{
		ID:             "queue-test-" + entry.ChangeID,
		Owner:          "submit-queue",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays:       overlays,
		ConflictPolicy: types.ConflictPolicyLastWrite,
	}

	ft, err := q.server.Views.MaterializeView(v)
	if err != nil {
		return false, fmt.Sprintf("materialize: %v", err)
	}

	// Write files to test directory.
	for _, f := range ft.Entries {
		content, err := q.server.Blobs.Get(f.ContentHash)
		if err != nil {
			return false, fmt.Sprintf("get blob %s: %v", f.Path, err)
		}
		fullPath := filepath.Join(testDir, f.Path)
		os.MkdirAll(filepath.Dir(fullPath), 0o755)
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			return false, fmt.Sprintf("write %s: %v", f.Path, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", q.testCmd)
	cmd.Dir = testDir
	out, err := cmd.CombinedOutput()
	output = string(out)

	if err != nil {
		return false, output
	}
	return true, output
}
