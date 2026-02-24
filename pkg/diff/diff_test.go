package diff

import (
	"strings"
	"testing"
)

func TestComputeNoDiff(t *testing.T) {
	p := Compute("hello\nworld\n", "hello\nworld\n", 3)
	if len(p.Hunks) != 0 {
		t.Fatalf("expected no hunks for identical content, got %d", len(p.Hunks))
	}
}

func TestComputeEmptyToContent(t *testing.T) {
	p := Compute("", "hello\nworld\n", 3)
	if len(p.Hunks) == 0 {
		t.Fatal("expected hunks for empty→content")
	}
	// All lines should be additions.
	for _, hunk := range p.Hunks {
		for _, line := range hunk.Lines {
			if line.Kind != LineAdd {
				t.Fatalf("expected all additions, got %c", line.Kind)
			}
		}
	}
}

func TestComputeContentToEmpty(t *testing.T) {
	p := Compute("hello\nworld\n", "", 3)
	if len(p.Hunks) == 0 {
		t.Fatal("expected hunks for content→empty")
	}
	for _, hunk := range p.Hunks {
		for _, line := range hunk.Lines {
			if line.Kind != LineDelete {
				t.Fatalf("expected all deletions, got %c", line.Kind)
			}
		}
	}
}

func TestComputeSimpleChange(t *testing.T) {
	old := "line1\nline2\nline3\n"
	new := "line1\nmodified\nline3\n"
	p := Compute(old, new, 3)
	if len(p.Hunks) == 0 {
		t.Fatal("expected hunks")
	}

	formatted := Format(p)
	if !strings.Contains(formatted, "-line2") {
		t.Fatalf("expected deletion of line2 in:\n%s", formatted)
	}
	if !strings.Contains(formatted, "+modified") {
		t.Fatalf("expected addition of modified in:\n%s", formatted)
	}
}

func TestComputeAddition(t *testing.T) {
	old := "line1\nline3\n"
	new := "line1\nline2\nline3\n"
	p := Compute(old, new, 3)
	formatted := Format(p)
	if !strings.Contains(formatted, "+line2") {
		t.Fatalf("expected addition of line2 in:\n%s", formatted)
	}
}

func TestComputeDeletion(t *testing.T) {
	old := "line1\nline2\nline3\n"
	new := "line1\nline3\n"
	p := Compute(old, new, 3)
	formatted := Format(p)
	if !strings.Contains(formatted, "-line2") {
		t.Fatalf("expected deletion of line2 in:\n%s", formatted)
	}
}

func TestApplySimple(t *testing.T) {
	old := "line1\nline2\nline3\n"
	new := "line1\nmodified\nline3\n"

	p := Compute(old, new, 3)
	result, err := Apply(old, p)
	if err != nil {
		t.Fatal(err)
	}
	if result != new {
		t.Fatalf("apply:\ngot:  %q\nwant: %q", result, new)
	}
}

func TestApplyAddition(t *testing.T) {
	old := "a\nc\n"
	new := "a\nb\nc\n"

	p := Compute(old, new, 3)
	result, err := Apply(old, p)
	if err != nil {
		t.Fatal(err)
	}
	if result != new {
		t.Fatalf("apply:\ngot:  %q\nwant: %q", result, new)
	}
}

func TestApplyDeletion(t *testing.T) {
	old := "a\nb\nc\n"
	new := "a\nc\n"

	p := Compute(old, new, 3)
	result, err := Apply(old, p)
	if err != nil {
		t.Fatal(err)
	}
	if result != new {
		t.Fatalf("apply:\ngot:  %q\nwant: %q", result, new)
	}
}

func TestApplyMultipleHunks(t *testing.T) {
	// Create a file with enough lines to produce separate hunks.
	var oldLines, newLines []string
	for i := range 20 {
		oldLines = append(oldLines, "line"+string(rune('A'+i)))
		newLines = append(newLines, "line"+string(rune('A'+i)))
	}
	newLines[2] = "CHANGED2"
	newLines[17] = "CHANGED17"

	old := strings.Join(oldLines, "\n") + "\n"
	new := strings.Join(newLines, "\n") + "\n"

	p := Compute(old, new, 2)
	result, err := Apply(old, p)
	if err != nil {
		t.Fatal(err)
	}
	if result != new {
		t.Fatalf("apply multiple hunks:\ngot:  %q\nwant: %q", result, new)
	}
}

func TestFormatAndParse(t *testing.T) {
	old := "line1\nline2\nline3\nline4\n"
	new := "line1\nchanged\nline3\nadded\nline4\n"

	p := Compute(old, new, 3)
	p.OldName = "a/file.txt"
	p.NewName = "b/file.txt"

	formatted := Format(p)

	if !strings.Contains(formatted, "--- a/file.txt") {
		t.Fatalf("missing old name header in:\n%s", formatted)
	}
	if !strings.Contains(formatted, "+++ b/file.txt") {
		t.Fatalf("missing new name header in:\n%s", formatted)
	}
	if !strings.Contains(formatted, "@@") {
		t.Fatalf("missing hunk header in:\n%s", formatted)
	}

	// Parse it back.
	parsed, err := Parse(formatted)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.OldName != "a/file.txt" {
		t.Fatalf("old name: got %q", parsed.OldName)
	}
	if len(parsed.Hunks) != len(p.Hunks) {
		t.Fatalf("hunks: got %d, want %d", len(parsed.Hunks), len(p.Hunks))
	}
}

func TestMerge3Clean(t *testing.T) {
	base := "line1\nline2\nline3\nline4\nline5\n"
	ours := "line1\nOUR CHANGE\nline3\nline4\nline5\n"
	theirs := "line1\nline2\nline3\nline4\nTHEIR CHANGE\n"

	result := Merge3(base, ours, theirs, "ours", "theirs")
	if !result.Clean {
		t.Fatal("expected clean merge")
	}
	if !strings.Contains(result.Content, "OUR CHANGE") {
		t.Fatalf("missing our change in:\n%s", result.Content)
	}
	if !strings.Contains(result.Content, "THEIR CHANGE") {
		t.Fatalf("missing their change in:\n%s", result.Content)
	}
}

func TestMerge3Conflict(t *testing.T) {
	base := "line1\nline2\nline3\n"
	ours := "line1\nOUR VERSION\nline3\n"
	theirs := "line1\nTHEIR VERSION\nline3\n"

	result := Merge3(base, ours, theirs, "ours", "theirs")
	if result.Clean {
		t.Fatal("expected conflict")
	}
	if len(result.Conflicts) == 0 {
		t.Fatal("expected at least one conflict")
	}
	if !strings.Contains(result.Content, "<<<<<<< ours") {
		t.Fatalf("missing ours marker in:\n%s", result.Content)
	}
	if !strings.Contains(result.Content, ">>>>>>> theirs") {
		t.Fatalf("missing theirs marker in:\n%s", result.Content)
	}
	if !strings.Contains(result.Content, "OUR VERSION") {
		t.Fatalf("missing our content in:\n%s", result.Content)
	}
	if !strings.Contains(result.Content, "THEIR VERSION") {
		t.Fatalf("missing their content in:\n%s", result.Content)
	}
}

func TestMerge3SameChange(t *testing.T) {
	base := "line1\nline2\nline3\n"
	both := "line1\nSAME CHANGE\nline3\n"

	result := Merge3(base, both, both, "ours", "theirs")
	if !result.Clean {
		t.Fatalf("expected clean merge when both sides make same change, got conflicts: %v", result.Conflicts)
	}
	if !strings.Contains(result.Content, "SAME CHANGE") {
		t.Fatalf("missing change in:\n%s", result.Content)
	}
	// Should not have duplicates.
	if strings.Count(result.Content, "SAME CHANGE") != 1 {
		t.Fatalf("expected exactly one occurrence of change in:\n%s", result.Content)
	}
}

func TestMerge3NoChanges(t *testing.T) {
	base := "line1\nline2\nline3\n"
	result := Merge3(base, base, base, "ours", "theirs")
	if !result.Clean {
		t.Fatal("expected clean merge with no changes")
	}
	if result.Content != base {
		t.Fatalf("content changed:\ngot:  %q\nwant: %q", result.Content, base)
	}
}

func TestMerge3OneEmpty(t *testing.T) {
	base := "line1\nline2\n"
	ours := "line1\nline2\nnew line\n"

	result := Merge3(base, ours, base, "ours", "theirs")
	if !result.Clean {
		t.Fatal("expected clean merge when only one side changes")
	}
	if !strings.Contains(result.Content, "new line") {
		t.Fatalf("missing our addition in:\n%s", result.Content)
	}
}

func TestRoundtripLargeFile(t *testing.T) {
	var oldLines []string
	for i := range 100 {
		oldLines = append(oldLines, "line "+string(rune('0'+(i/10)))+string(rune('0'+(i%10))))
	}

	newLines := make([]string, len(oldLines))
	copy(newLines, oldLines)
	newLines[10] = "CHANGED_10"
	newLines[50] = "CHANGED_50"
	newLines[90] = "CHANGED_90"

	old := strings.Join(oldLines, "\n") + "\n"
	new := strings.Join(newLines, "\n") + "\n"

	p := Compute(old, new, 3)
	result, err := Apply(old, p)
	if err != nil {
		t.Fatal(err)
	}
	if result != new {
		t.Fatalf("round-trip failed on large file")
	}
}
