package server

import (
	"fmt"

	"github.com/re-cinq/patchwork/pkg/types"
)

// RebaseResult contains the result of rebasing a set of operations.
type RebaseResult struct {
	// Original operations (before rebase).
	OriginalOps []*types.Operation
	// Rebased operations (after rebase, with new sequence numbers).
	RebasedOps []*types.Operation
	// Conflicts detected during rebase.
	Conflicts []RebaseConflict
}

// RebaseConflict describes a conflict found during rebasing.
type RebaseConflict struct {
	Path          string
	ChangeID      string
	ConflictingOp *types.Operation // the landed op that conflicts
	Message       string
}

// RebaseChange rebases a change's operations onto the current log head.
// This is used when the submit queue lands a change — the change's operations
// may have been created against an older log state, and need to be updated
// to reference the current head.
//
// The function:
// 1. Gets the change's current version operations
// 2. Checks for conflicts with operations that landed since the change's base_seq
// 3. Appends new copies of the operations with updated parent_seq pointing to current head
// 4. Returns the rebased operations
func (s *Server) RebaseChange(changeID string) (*RebaseResult, error) {
	ch, err := s.Changes.Get(changeID)
	if err != nil {
		return nil, fmt.Errorf("rebase: get change: %w", err)
	}

	if ch.CurrentVersion == 0 || len(ch.Versions) == 0 {
		return nil, fmt.Errorf("rebase: change %s has no versions", changeID)
	}

	latestVersion := ch.Versions[len(ch.Versions)-1]
	if len(latestVersion.Operations) == 0 {
		return nil, fmt.Errorf("rebase: change %s version %d has no operations", changeID, latestVersion.Number)
	}

	// Get the current head.
	head, err := s.OpLog.Head()
	if err != nil {
		return nil, fmt.Errorf("rebase: get head: %w", err)
	}

	// If the change was already based on the current head, no rebase needed.
	if latestVersion.BaseSeq >= head {
		// Already up-to-date.
		var ops []*types.Operation
		for _, seq := range latestVersion.Operations {
			op, err := s.OpLog.Get(seq)
			if err != nil {
				return nil, fmt.Errorf("rebase: get op %d: %w", seq, err)
			}
			ops = append(ops, op)
		}
		return &RebaseResult{OriginalOps: ops, RebasedOps: ops}, nil
	}

	// Get the original operations.
	var origOps []*types.Operation
	for _, seq := range latestVersion.Operations {
		op, err := s.OpLog.Get(seq)
		if err != nil {
			return nil, fmt.Errorf("rebase: get op %d: %w", seq, err)
		}
		origOps = append(origOps, op)
	}

	// Check for conflicts: get all operations that landed between the change's
	// base_seq and the current head.
	landedSince, err := s.OpLog.GetRange(latestVersion.BaseSeq+1, head)
	if err != nil {
		return nil, fmt.Errorf("rebase: get landed ops: %w", err)
	}

	// Build a set of paths modified by landed operations.
	landedPaths := make(map[string]*types.Operation) // path → latest landed op
	for _, op := range landedSince {
		landedCh, err := s.Changes.Get(op.ChangeID)
		if err != nil {
			continue
		}
		if landedCh.Status != types.ChangeStatusLanded {
			continue
		}
		landedPaths[op.Path] = op
	}

	// Check for path-level conflicts.
	var conflicts []RebaseConflict
	for _, op := range origOps {
		if landedOp, ok := landedPaths[op.Path]; ok {
			// Same path was modified — this is a potential conflict.
			conflicts = append(conflicts, RebaseConflict{
				Path:          op.Path,
				ChangeID:      changeID,
				ConflictingOp: landedOp,
				Message: fmt.Sprintf("path %s modified by landed op #%d (change %s)",
					op.Path, landedOp.ID, landedOp.ChangeID),
			})
		}
	}

	// Append rebased copies of the operations with updated parent_seq.
	// New version number for the rebased operations.
	newVersion := ch.CurrentVersion + 1
	var rebasedOps []*types.Operation
	var rebasedSeqs []uint64

	for _, op := range origOps {
		rebased := &types.Operation{
			AgentID:     op.AgentID,
			ChangeID:    op.ChangeID,
			Version:     newVersion,
			OpType:      op.OpType,
			Path:        op.Path,
			ContentHash: op.ContentHash,
			DiffHash:    op.DiffHash,
			OldPath:     op.OldPath,
			ParentSeq:   head,
			Metadata:    op.Metadata,
		}

		// Add rebase metadata.
		if rebased.Metadata == nil {
			rebased.Metadata = make(map[string]any)
		}
		rebased.Metadata["rebased_from"] = op.ID
		rebased.Metadata["rebase_base_seq"] = head

		appended, err := s.OpLog.Append(rebased)
		if err != nil {
			return nil, fmt.Errorf("rebase: append rebased op: %w", err)
		}
		rebasedOps = append(rebasedOps, appended)
		rebasedSeqs = append(rebasedSeqs, appended.ID)
	}

	// Create a new version with the rebased operations.
	_, err = s.Changes.AddVersion(changeID, head, fmt.Sprintf("rebased onto seq %d", head), rebasedSeqs)
	if err != nil {
		return nil, fmt.Errorf("rebase: create version: %w", err)
	}

	return &RebaseResult{
		OriginalOps: origOps,
		RebasedOps:  rebasedOps,
		Conflicts:   conflicts,
	}, nil
}

// CheckConflicts checks if a change has path-level conflicts with operations
// that have landed since the change's base_seq.
func (s *Server) CheckConflicts(changeID string) ([]RebaseConflict, error) {
	ch, err := s.Changes.Get(changeID)
	if err != nil {
		return nil, fmt.Errorf("conflicts: get change: %w", err)
	}

	if ch.CurrentVersion == 0 || len(ch.Versions) == 0 {
		return nil, nil
	}

	latestVersion := ch.Versions[len(ch.Versions)-1]
	head, err := s.OpLog.Head()
	if err != nil {
		return nil, fmt.Errorf("conflicts: get head: %w", err)
	}

	if latestVersion.BaseSeq >= head {
		return nil, nil // no new operations since base
	}

	// Get the change's operations.
	changePaths := make(map[string]bool)
	for _, seq := range latestVersion.Operations {
		op, err := s.OpLog.Get(seq)
		if err != nil {
			continue
		}
		changePaths[op.Path] = true
	}

	// Get landed operations since the change's base.
	landedSince, err := s.OpLog.GetRange(latestVersion.BaseSeq+1, head)
	if err != nil {
		return nil, fmt.Errorf("conflicts: get landed ops: %w", err)
	}

	var conflicts []RebaseConflict
	for _, op := range landedSince {
		landedCh, err := s.Changes.Get(op.ChangeID)
		if err != nil {
			continue
		}
		if landedCh.Status != types.ChangeStatusLanded {
			continue
		}
		if changePaths[op.Path] {
			conflicts = append(conflicts, RebaseConflict{
				Path:          op.Path,
				ChangeID:      changeID,
				ConflictingOp: op,
				Message: fmt.Sprintf("path %s modified by landed op #%d (change %s)",
					op.Path, op.ID, op.ChangeID),
			})
		}
	}

	return conflicts, nil
}
