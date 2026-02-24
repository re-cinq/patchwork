// Package diff provides unified diff generation, application, and 3-way merge.
package diff

import (
	"fmt"
	"strings"
)

// Hunk represents a contiguous region of changes in a unified diff.
type Hunk struct {
	OldStart int    // 1-based line number in the old file
	OldCount int    // number of lines from the old file
	NewStart int    // 1-based line number in the new file
	NewCount int    // number of lines from the new file
	Lines    []Line // the diff lines (context, add, delete)
}

// Line represents a single line in a diff hunk.
type Line struct {
	Kind    LineKind
	Content string
}

// LineKind categorizes a diff line.
type LineKind byte

const (
	LineContext LineKind = ' '
	LineAdd     LineKind = '+'
	LineDelete  LineKind = '-'
)

// Patch represents a unified diff between two files.
type Patch struct {
	OldName string
	NewName string
	Hunks   []Hunk
}

// Compute generates a unified diff between old and new content.
// contextLines controls how many lines of context surround each change (default 3).
func Compute(oldContent, newContent string, contextLines int) *Patch {
	if contextLines < 0 {
		contextLines = 3
	}

	oldLines := splitLines(oldContent)
	newLines := splitLines(newContent)

	edits := lcsEditScript(oldLines, newLines)
	hunks := buildHunks(oldLines, newLines, edits, contextLines)

	return &Patch{Hunks: hunks}
}

// Apply applies a patch to the given content, returning the result.
func Apply(content string, patch *Patch) (string, error) {
	lines := splitLines(content)
	var result []string
	lineIdx := 0 // 0-based index into old lines

	for _, hunk := range patch.Hunks {
		hunkStart := hunk.OldStart - 1 // convert to 0-based

		// Copy unchanged lines before this hunk.
		for lineIdx < hunkStart && lineIdx < len(lines) {
			result = append(result, lines[lineIdx])
			lineIdx++
		}

		// Process hunk lines.
		for _, dl := range hunk.Lines {
			switch dl.Kind {
			case LineContext:
				if lineIdx < len(lines) {
					result = append(result, lines[lineIdx])
					lineIdx++
				}
			case LineAdd:
				result = append(result, dl.Content)
			case LineDelete:
				lineIdx++ // skip old line
			}
		}
	}

	// Copy remaining unchanged lines.
	for lineIdx < len(lines) {
		result = append(result, lines[lineIdx])
		lineIdx++
	}

	return joinLines(result), nil
}

// Format renders a Patch as a unified diff string.
func Format(p *Patch) string {
	var b strings.Builder

	if p.OldName != "" || p.NewName != "" {
		oldName := p.OldName
		if oldName == "" {
			oldName = "a"
		}
		newName := p.NewName
		if newName == "" {
			newName = "b"
		}
		fmt.Fprintf(&b, "--- %s\n", oldName)
		fmt.Fprintf(&b, "+++ %s\n", newName)
	}

	for _, hunk := range p.Hunks {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n",
			hunk.OldStart, hunk.OldCount,
			hunk.NewStart, hunk.NewCount)
		for _, line := range hunk.Lines {
			fmt.Fprintf(&b, "%c%s\n", line.Kind, line.Content)
		}
	}

	return b.String()
}

// Parse parses a unified diff string into a Patch.
func Parse(diffText string) (*Patch, error) {
	lines := strings.Split(diffText, "\n")
	p := &Patch{}
	i := 0

	for i < len(lines) {
		if strings.HasPrefix(lines[i], "--- ") {
			p.OldName = strings.TrimPrefix(lines[i], "--- ")
			i++
			if i < len(lines) && strings.HasPrefix(lines[i], "+++ ") {
				p.NewName = strings.TrimPrefix(lines[i], "+++ ")
				i++
			}
			break
		}
		if strings.HasPrefix(lines[i], "@@") {
			break
		}
		i++
	}

	for i < len(lines) {
		line := lines[i]
		if !strings.HasPrefix(line, "@@") {
			i++
			continue
		}

		var hunk Hunk
		_, err := fmt.Sscanf(line, "@@ -%d,%d +%d,%d @@",
			&hunk.OldStart, &hunk.OldCount, &hunk.NewStart, &hunk.NewCount)
		if err != nil {
			_, err = fmt.Sscanf(line, "@@ -%d +%d @@", &hunk.OldStart, &hunk.NewStart)
			if err != nil {
				i++
				continue
			}
			hunk.OldCount = 1
			hunk.NewCount = 1
		}
		i++

		for i < len(lines) {
			if strings.HasPrefix(lines[i], "@@") {
				break
			}
			if len(lines[i]) == 0 {
				i++
				continue
			}
			kind := LineKind(lines[i][0])
			content := ""
			if len(lines[i]) > 1 {
				content = lines[i][1:]
			}
			switch kind {
			case LineContext, LineAdd, LineDelete:
				hunk.Lines = append(hunk.Lines, Line{Kind: kind, Content: content})
			default:
				hunk.Lines = append(hunk.Lines, Line{Kind: LineContext, Content: lines[i]})
			}
			i++
		}

		p.Hunks = append(p.Hunks, hunk)
	}

	return p, nil
}

// --- LCS-based diff algorithm ---

type editKind int

const (
	editEqual  editKind = iota
	editInsert
	editRemove
)

type edit struct {
	kind editKind
	oldI int // index in old (for equal/remove)
	newI int // index in new (for equal/insert)
}

// lcsEditScript computes the edit script between two line sequences using LCS.
func lcsEditScript(a, b []string) []edit {
	n := len(a)
	m := len(b)

	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 {
		edits := make([]edit, m)
		for i := range m {
			edits[i] = edit{kind: editInsert, newI: i}
		}
		return edits
	}
	if m == 0 {
		edits := make([]edit, n)
		for i := range n {
			edits[i] = edit{kind: editRemove, oldI: i}
		}
		return edits
	}

	// Build LCS table.
	// dp[i][j] = length of LCS of a[0..i-1] and b[0..j-1]
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}

	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			if a[i-1] == b[j-1] {
				dp[i][j] = dp[i-1][j-1] + 1
			} else if dp[i-1][j] >= dp[i][j-1] {
				dp[i][j] = dp[i-1][j]
			} else {
				dp[i][j] = dp[i][j-1]
			}
		}
	}

	// Backtrack to build edit script.
	var edits []edit
	i, j := n, m

	for i > 0 || j > 0 {
		if i > 0 && j > 0 && a[i-1] == b[j-1] {
			edits = append(edits, edit{kind: editEqual, oldI: i - 1, newI: j - 1})
			i--
			j--
		} else if j > 0 && (i == 0 || dp[i][j-1] >= dp[i-1][j]) {
			edits = append(edits, edit{kind: editInsert, newI: j - 1})
			j--
		} else {
			edits = append(edits, edit{kind: editRemove, oldI: i - 1})
			i--
		}
	}

	// Reverse (built backwards).
	for l, r := 0, len(edits)-1; l < r; l, r = l+1, r-1 {
		edits[l], edits[r] = edits[r], edits[l]
	}

	return edits
}

func buildHunks(oldLines, newLines []string, edits []edit, contextLines int) []Hunk {
	if len(edits) == 0 {
		return nil
	}

	// Check if there are any actual changes.
	hasChange := false
	for _, e := range edits {
		if e.kind != editEqual {
			hasChange = true
			break
		}
	}
	if !hasChange {
		return nil
	}

	// Find contiguous change regions (ranges of non-equal edits).
	type region struct{ start, end int }
	var regions []region
	inChange := false
	var curStart int

	for i, e := range edits {
		if e.kind != editEqual {
			if !inChange {
				curStart = i
				inChange = true
			}
		} else if inChange {
			regions = append(regions, region{curStart, i})
			inChange = false
		}
	}
	if inChange {
		regions = append(regions, region{curStart, len(edits)})
	}

	if len(regions) == 0 {
		return nil
	}

	// Merge nearby regions (within 2*contextLines edits of each other).
	var merged []region
	cur := regions[0]
	for i := 1; i < len(regions); i++ {
		gap := regions[i].start - cur.end
		if gap <= 2*contextLines {
			cur.end = regions[i].end
		} else {
			merged = append(merged, cur)
			cur = regions[i]
		}
	}
	merged = append(merged, cur)

	// Build a hunk for each merged region, including context.
	var hunks []Hunk
	for _, r := range merged {
		start := r.start - contextLines
		if start < 0 {
			start = 0
		}
		end := r.end + contextLines
		if end > len(edits) {
			end = len(edits)
		}

		var hunk Hunk
		oldStart, newStart := 0, 0
		oldCount, newCount := 0, 0
		first := true

		for idx := start; idx < end; idx++ {
			e := edits[idx]
			switch e.kind {
			case editEqual:
				if first {
					oldStart = e.oldI + 1
					newStart = e.newI + 1
					first = false
				}
				hunk.Lines = append(hunk.Lines, Line{Kind: LineContext, Content: oldLines[e.oldI]})
				oldCount++
				newCount++
			case editRemove:
				if first {
					oldStart = e.oldI + 1
					// Compute newStart from surrounding context.
					newStart = e.oldI + 1 // approximate
					for look := idx + 1; look < len(edits); look++ {
						if edits[look].kind == editEqual {
							newStart = edits[look].newI + 1 - newCount
							break
						}
						if edits[look].kind == editInsert {
							newStart = edits[look].newI + 1
							break
						}
					}
					first = false
				}
				hunk.Lines = append(hunk.Lines, Line{Kind: LineDelete, Content: oldLines[e.oldI]})
				oldCount++
			case editInsert:
				if first {
					oldStart = e.newI + 1 // approximate
					newStart = e.newI + 1
					for look := idx + 1; look < len(edits); look++ {
						if edits[look].kind == editEqual {
							oldStart = edits[look].oldI + 1 - oldCount
							break
						}
						if edits[look].kind == editRemove {
							oldStart = edits[look].oldI + 1
							break
						}
					}
					first = false
				}
				hunk.Lines = append(hunk.Lines, Line{Kind: LineAdd, Content: newLines[e.newI]})
				newCount++
			}
		}

		hunk.OldStart = oldStart
		hunk.OldCount = oldCount
		hunk.NewStart = newStart
		hunk.NewCount = newCount
		hunks = append(hunks, hunk)
	}

	return hunks
}

// --- Helpers ---

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
