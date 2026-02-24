package diff

import (
	"fmt"
	"strings"
)

// MergeResult contains the outcome of a 3-way merge.
type MergeResult struct {
	// Content is the merged content. If there are conflicts, it contains
	// conflict markers (<<<<<<< / ======= / >>>>>>>).
	Content string

	// Clean is true if the merge completed without conflicts.
	Clean bool

	// Conflicts lists the conflicting regions.
	Conflicts []Conflict
}

// Conflict describes a single conflicting region in a 3-way merge.
type Conflict struct {
	// StartLine is the 1-based line number where the conflict starts in the merged output.
	StartLine int

	// OursContent is the content from "ours" (the local change).
	OursContent string

	// TheirsContent is the content from "theirs" (the remote change).
	TheirsContent string
}

// Merge3 performs a 3-way merge between two modified versions of a common base.
//
//   - base: the common ancestor
//   - ours: our modified version
//   - theirs: their modified version
//   - oursLabel/theirsLabel: labels for conflict markers
//
// The algorithm:
//  1. Compute edits from base→ours and base→theirs
//  2. Walk through both edit streams, detecting overlaps
//  3. Non-overlapping edits from either side are applied cleanly
//  4. Overlapping edits that agree are applied once
//  5. Overlapping edits that disagree produce conflict markers
func Merge3(base, ours, theirs, oursLabel, theirsLabel string) *MergeResult {
	if oursLabel == "" {
		oursLabel = "ours"
	}
	if theirsLabel == "" {
		theirsLabel = "theirs"
	}

	baseLines := splitLines(base)
	oursLines := splitLines(ours)
	theirsLines := splitLines(theirs)

	// Compute changes from base to each side.
	oursChanges := computeLineChanges(baseLines, oursLines)
	theirsChanges := computeLineChanges(baseLines, theirsLines)

	var result []string
	var conflicts []Conflict
	clean := true

	baseIdx := 0
	oursIdx := 0
	theirsIdx := 0

	for baseIdx < len(baseLines) || oursIdx < len(oursChanges) || theirsIdx < len(theirsChanges) {
		// Find the next change from either side.
		oursChange := nextChange(oursChanges, oursIdx)
		theirsChange := nextChange(theirsChanges, theirsIdx)

		if oursChange == nil && theirsChange == nil {
			// No more changes — copy remaining base lines.
			for baseIdx < len(baseLines) {
				result = append(result, baseLines[baseIdx])
				baseIdx++
			}
			break
		}

		// Determine which change comes first.
		if oursChange != nil && (theirsChange == nil || oursChange.baseStart < theirsChange.baseStart) {
			// Our change comes first. Check for overlap.
			if theirsChange != nil && oursChange.baseEnd > theirsChange.baseStart {
				// Overlap — potential conflict.
				overlapEnd := max(oursChange.baseEnd, theirsChange.baseEnd)

				// Copy base lines up to the overlap start.
				overlapStart := min(oursChange.baseStart, theirsChange.baseStart)
				for baseIdx < overlapStart {
					result = append(result, baseLines[baseIdx])
					baseIdx++
				}

				// Extract what each side wants for the overlapping region.
				oursContent := oursChange.newLines
				theirsContent := theirsChange.newLines

				if sliceEqual(oursContent, theirsContent) {
					// Both sides made the same change — apply once.
					result = append(result, oursContent...)
				} else {
					// Real conflict.
					clean = false
					conflicts = append(conflicts, Conflict{
						StartLine:     len(result) + 1,
						OursContent:   strings.Join(oursContent, "\n"),
						TheirsContent: strings.Join(theirsContent, "\n"),
					})
					result = append(result, fmt.Sprintf("<<<<<<< %s", oursLabel))
					result = append(result, oursContent...)
					result = append(result, "=======")
					result = append(result, theirsContent...)
					result = append(result, fmt.Sprintf(">>>>>>> %s", theirsLabel))
				}

				baseIdx = overlapEnd
				// Advance both edit indices past this overlap.
				oursIdx = advancePast(oursChanges, oursIdx, overlapEnd)
				theirsIdx = advancePast(theirsChanges, theirsIdx, overlapEnd)
			} else {
				// No overlap — apply our change cleanly.
				for baseIdx < oursChange.baseStart {
					result = append(result, baseLines[baseIdx])
					baseIdx++
				}
				result = append(result, oursChange.newLines...)
				baseIdx = oursChange.baseEnd
				oursIdx = advancePast(oursChanges, oursIdx, oursChange.baseEnd)
			}
		} else if theirsChange != nil {
			// Their change comes first (or they're equal and ours is nil). Check for overlap.
			if oursChange != nil && theirsChange.baseEnd > oursChange.baseStart {
				// Overlap — handled symmetrically above, but we need to handle the case
				// where theirsChange starts first.
				overlapEnd := max(oursChange.baseEnd, theirsChange.baseEnd)
				overlapStart := min(oursChange.baseStart, theirsChange.baseStart)

				for baseIdx < overlapStart {
					result = append(result, baseLines[baseIdx])
					baseIdx++
				}

				oursContent := oursChange.newLines
				theirsContent := theirsChange.newLines

				if sliceEqual(oursContent, theirsContent) {
					result = append(result, oursContent...)
				} else {
					clean = false
					conflicts = append(conflicts, Conflict{
						StartLine:     len(result) + 1,
						OursContent:   strings.Join(oursContent, "\n"),
						TheirsContent: strings.Join(theirsContent, "\n"),
					})
					result = append(result, fmt.Sprintf("<<<<<<< %s", oursLabel))
					result = append(result, oursContent...)
					result = append(result, "=======")
					result = append(result, theirsContent...)
					result = append(result, fmt.Sprintf(">>>>>>> %s", theirsLabel))
				}

				baseIdx = overlapEnd
				oursIdx = advancePast(oursChanges, oursIdx, overlapEnd)
				theirsIdx = advancePast(theirsChanges, theirsIdx, overlapEnd)
			} else {
				// No overlap — apply their change cleanly.
				for baseIdx < theirsChange.baseStart {
					result = append(result, baseLines[baseIdx])
					baseIdx++
				}
				result = append(result, theirsChange.newLines...)
				baseIdx = theirsChange.baseEnd
				theirsIdx = advancePast(theirsChanges, theirsIdx, theirsChange.baseEnd)
			}
		}
	}

	return &MergeResult{
		Content:   joinLines(result),
		Clean:     clean,
		Conflicts: conflicts,
	}
}

// lineChange represents a contiguous change from base to a modified version.
type lineChange struct {
	baseStart int      // start index in base (inclusive)
	baseEnd   int      // end index in base (exclusive)
	newLines  []string // replacement lines
}

// computeLineChanges finds contiguous regions where the modified version
// differs from the base.
func computeLineChanges(base, modified []string) []lineChange {
	edits := lcsEditScript(base, modified)

	var changes []lineChange
	var current *lineChange

	for _, e := range edits {
		switch e.kind {
		case editEqual:
			if current != nil {
				changes = append(changes, *current)
				current = nil
			}
		case editRemove:
			if current == nil {
				current = &lineChange{baseStart: e.oldI, baseEnd: e.oldI + 1}
			} else {
				current.baseEnd = e.oldI + 1
			}
		case editInsert:
			if current == nil {
				// Insertion without a preceding delete — place it at the current base position.
				pos := 0
				if e.newI < len(modified) {
					// Find the base position by looking at surrounding context.
					pos = findBasePosition(edits, e.newI, len(base))
				}
				current = &lineChange{baseStart: pos, baseEnd: pos}
			}
			current.newLines = append(current.newLines, modified[e.newI])
		}
	}

	if current != nil {
		changes = append(changes, *current)
	}

	return changes
}

// findBasePosition determines the base line index corresponding to a new-file insertion.
func findBasePosition(edits []edit, newIdx int, baseLen int) int {
	// Look backwards for the last equal or remove edit to find our position.
	for i := range edits {
		e := edits[i]
		if e.kind == editInsert && e.newI == newIdx {
			// Scan backwards for context.
			for j := i - 1; j >= 0; j-- {
				if edits[j].kind == editEqual {
					return edits[j].oldI + 1
				}
				if edits[j].kind == editRemove {
					return edits[j].oldI
				}
			}
			return 0
		}
	}
	return baseLen
}

func nextChange(changes []lineChange, idx int) *lineChange {
	if idx >= len(changes) {
		return nil
	}
	return &changes[idx]
}

func advancePast(changes []lineChange, idx, baseEnd int) int {
	for idx < len(changes) && changes[idx].baseEnd <= baseEnd {
		idx++
	}
	// Also advance past changes that start before baseEnd.
	for idx < len(changes) && changes[idx].baseStart < baseEnd {
		idx++
	}
	return idx
}

func sliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
