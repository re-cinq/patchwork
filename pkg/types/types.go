// Package types defines the core data structures for the Patchwork version control system.
package types

import (
	"time"
)

// OpType represents the type of file operation.
type OpType string

const (
	OpFileCreate OpType = "create"
	OpFileModify OpType = "modify"
	OpFileDelete OpType = "delete"
	OpFileRename OpType = "rename"
	OpFileCopy   OpType = "copy"
)

// Operation represents a single file-level change recorded in the operation log.
type Operation struct {
	ID          uint64            `json:"id"`
	Timestamp   time.Time         `json:"timestamp"`
	AgentID     string            `json:"agent_id"`
	ChangeID    string            `json:"change_id"`
	Version     uint32            `json:"version"`
	OpType      OpType            `json:"op_type"`
	Path        string            `json:"path"`
	ContentHash string            `json:"content_hash,omitempty"`
	DiffHash    string            `json:"diff_hash,omitempty"`
	OldPath     string            `json:"old_path,omitempty"`
	ParentSeq   uint64            `json:"parent_seq"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
}

// ChangeStatus represents the lifecycle state of a change.
type ChangeStatus string

const (
	ChangeStatusDraft     ChangeStatus = "draft"
	ChangeStatusReady     ChangeStatus = "ready"
	ChangeStatusTesting   ChangeStatus = "testing"
	ChangeStatusLanded    ChangeStatus = "landed"
	ChangeStatusAbandoned ChangeStatus = "abandoned"
)

// Change represents a named unit of work containing one or more versions.
type Change struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Author         string            `json:"author"`
	Target         string            `json:"target"`
	Status         ChangeStatus      `json:"status"`
	CurrentVersion uint32            `json:"current_version"`
	Versions       []Version         `json:"versions"`
	Dependencies   []string          `json:"dependencies,omitempty"`
	Metadata       map[string]any    `json:"metadata,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// Version represents a snapshot of a change at a point in time.
type Version struct {
	Number     uint32      `json:"number"`
	Operations []uint64    `json:"operations"`
	BaseSeq    uint64      `json:"base_seq"`
	CreatedAt  time.Time   `json:"created_at"`
	Message    string      `json:"message"`
	TestResult *TestResult `json:"test_result,omitempty"`
}

// TestResult records the outcome of a CI test run.
type TestResult struct {
	Status  TestStatus `json:"status"`
	Output  string     `json:"output,omitempty"`
	StartAt time.Time  `json:"start_at"`
	EndAt   time.Time  `json:"end_at"`
}

// TestStatus represents the result of a test run.
type TestStatus string

const (
	TestStatusPending TestStatus = "pending"
	TestStatusRunning TestStatus = "running"
	TestStatusPassed  TestStatus = "passed"
	TestStatusFailed  TestStatus = "failed"
)

// ConflictPolicy determines how view materialization handles conflicts.
type ConflictPolicy string

const (
	ConflictPolicyWarn     ConflictPolicy = "warn"
	ConflictPolicyLastWrite ConflictPolicy = "last_write"
	ConflictPolicyManual   ConflictPolicy = "manual"
)

// ViewBaseType determines how the base of a view is computed.
type ViewBaseType string

const (
	ViewBaseMainAtSeq    ViewBaseType = "main_at_seq"
	ViewBaseMainAtLatest ViewBaseType = "main_at_latest"
)

// ViewBase defines the starting point for a view.
type ViewBase struct {
	Type ViewBaseType `json:"type"`
	Seq  uint64       `json:"seq,omitempty"`
}

// Overlay layers a specific change version on top of a view.
type Overlay struct {
	ChangeID string `json:"change_id"`
	Version  uint32 `json:"version"`
	Pin      bool   `json:"pin"`
}

// View represents a composable projection of the codebase.
type View struct {
	ID             string         `json:"id"`
	Owner          string         `json:"owner"`
	Base           ViewBase       `json:"base"`
	Overlays       []Overlay      `json:"overlays"`
	ConflictPolicy ConflictPolicy `json:"conflict_policy"`
}

// EventType categorizes system events.
type EventType string

const (
	EventOpAppended       EventType = "op_appended"
	EventChangeLanded     EventType = "change_landed"
	EventConflictDetected EventType = "conflict_detected"
	EventTestResult       EventType = "test_result"
	EventQueuePosition    EventType = "queue_position"
)

// Event represents a notification from the system.
type Event struct {
	Type      EventType      `json:"type"`
	Timestamp time.Time      `json:"timestamp"`
	Data      map[string]any `json:"data"`
}

// ConflictEvent provides structured information about a file conflict.
type ConflictEvent struct {
	Type           string `json:"type"`
	Path           string `json:"path"`
	YourChange     string `json:"your_change"`
	YourVersion    uint32 `json:"your_version"`
	ConflictingOp  uint64 `json:"conflicting_op"`
	BaseContent    string `json:"base_content"`
	YourContent    string `json:"your_content"`
	TheirContent   string `json:"their_content"`
	ConflictMarkers string `json:"conflict_markers,omitempty"`
}

// FileEntry represents a file in a materialized file tree.
type FileEntry struct {
	Path        string `json:"path"`
	ContentHash string `json:"content_hash"`
	IsConflict  bool   `json:"is_conflict,omitempty"`
	ConflictInfo *ConflictEvent `json:"conflict_info,omitempty"`
}

// FileTree is the result of materializing a view.
type FileTree struct {
	ViewID  string      `json:"view_id"`
	Seq     uint64      `json:"seq"`
	Entries []FileEntry `json:"entries"`
}

// QueueEntry represents a change waiting in the submit queue.
type QueueEntry struct {
	ChangeID   string     `json:"change_id"`
	Version    uint32     `json:"version"`
	EnteredAt  time.Time  `json:"entered_at"`
	TestStatus TestStatus `json:"test_status"`
	Position   int        `json:"position"`
}

// Diff stores a unified diff between two file versions.
type Diff struct {
	BaseHash   string `json:"base_hash"`
	ResultHash string `json:"result_hash"`
	Patch      []byte `json:"patch"`
}
