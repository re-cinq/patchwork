package change

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/re-cinq/patchwork/pkg/types"

	_ "github.com/mattn/go-sqlite3"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	s, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateAndGet(t *testing.T) {
	s := newTestStore(t)

	ch, err := s.Create("auth-refactor", "Auth refactor", "agent-1", "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch.ID != "auth-refactor" {
		t.Fatalf("id: got %q, want %q", ch.ID, "auth-refactor")
	}
	if ch.Status != types.ChangeStatusDraft {
		t.Fatalf("status: got %q, want %q", ch.Status, types.ChangeStatusDraft)
	}

	got, err := s.Get("auth-refactor")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Auth refactor" {
		t.Fatalf("title: got %q, want %q", got.Title, "Auth refactor")
	}
}

func TestAddVersion(t *testing.T) {
	s := newTestStore(t)
	s.Create("ch-1", "Test change", "agent-1", "main", nil)

	v1, err := s.AddVersion("ch-1", 10, "initial implementation", []uint64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	if v1.Number != 1 {
		t.Fatalf("version: got %d, want 1", v1.Number)
	}
	if len(v1.Operations) != 3 {
		t.Fatalf("ops: got %d, want 3", len(v1.Operations))
	}

	v2, err := s.AddVersion("ch-1", 20, "fixed tests", []uint64{4, 5})
	if err != nil {
		t.Fatal(err)
	}
	if v2.Number != 2 {
		t.Fatalf("version: got %d, want 2", v2.Number)
	}

	ch, _ := s.Get("ch-1")
	if ch.CurrentVersion != 2 {
		t.Fatalf("current_version: got %d, want 2", ch.CurrentVersion)
	}
	if len(ch.Versions) != 2 {
		t.Fatalf("versions: got %d, want 2", len(ch.Versions))
	}
}

func TestUpdateStatus(t *testing.T) {
	s := newTestStore(t)
	s.Create("ch-1", "Test", "a", "main", nil)

	if err := s.UpdateStatus("ch-1", types.ChangeStatusReady); err != nil {
		t.Fatal(err)
	}

	ch, _ := s.Get("ch-1")
	if ch.Status != types.ChangeStatusReady {
		t.Fatalf("status: got %q, want %q", ch.Status, types.ChangeStatusReady)
	}
}

func TestList(t *testing.T) {
	s := newTestStore(t)
	s.Create("ch-1", "First", "a", "main", nil)
	s.Create("ch-2", "Second", "b", "main", nil)
	s.Create("ch-3", "Third", "a", "main", nil)

	all, err := s.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("all: got %d, want 3", len(all))
	}

	s.UpdateStatus("ch-2", types.ChangeStatusReady)
	ready := types.ChangeStatusReady
	filtered, err := s.List(&ready)
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 {
		t.Fatalf("filtered: got %d, want 1", len(filtered))
	}
	if filtered[0].ID != "ch-2" {
		t.Fatalf("filtered[0].id: got %q, want %q", filtered[0].ID, "ch-2")
	}
}

func TestDependencies(t *testing.T) {
	s := newTestStore(t)
	ch, err := s.Create("ch-2", "Dependent", "a", "main", []string{"ch-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Dependencies) != 1 || ch.Dependencies[0] != "ch-1" {
		t.Fatalf("deps: got %v, want [ch-1]", ch.Dependencies)
	}

	got, _ := s.Get("ch-2")
	if len(got.Dependencies) != 1 || got.Dependencies[0] != "ch-1" {
		t.Fatalf("deps after get: got %v, want [ch-1]", got.Dependencies)
	}
}

func TestUpdateMetadata(t *testing.T) {
	s := newTestStore(t)
	s.Create("ch-1", "Test", "a", "main", nil)

	err := s.UpdateMetadata("ch-1", map[string]any{
		"cost_usd": 0.04,
		"agent":    "security-reviewer",
	})
	if err != nil {
		t.Fatal(err)
	}

	ch, _ := s.Get("ch-1")
	if ch.Metadata["agent"] != "security-reviewer" {
		t.Fatalf("metadata.agent: got %v, want security-reviewer", ch.Metadata["agent"])
	}
}

func TestGetDependencyChain(t *testing.T) {
	s := newTestStore(t)

	// Create a dependency chain: A <- B <- C
	s.Create("ch-a", "Base", "a", "main", nil)
	s.Create("ch-b", "Mid", "a", "main", []string{"ch-a"})
	s.Create("ch-c", "Top", "a", "main", []string{"ch-b"})

	chain, err := s.GetDependencyChain("ch-c")
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 2 {
		t.Fatalf("chain length: got %d, want 2", len(chain))
	}
	// Topological order: ch-a first, then ch-b.
	if chain[0].ID != "ch-a" {
		t.Fatalf("chain[0]: got %q, want ch-a", chain[0].ID)
	}
	if chain[1].ID != "ch-b" {
		t.Fatalf("chain[1]: got %q, want ch-b", chain[1].ID)
	}
}

func TestAreDependenciesLanded(t *testing.T) {
	s := newTestStore(t)

	s.Create("ch-a", "Base", "a", "main", nil)
	s.Create("ch-b", "Dep", "a", "main", []string{"ch-a"})

	// Before landing ch-a.
	landed, notLanded, err := s.AreDependenciesLanded("ch-b")
	if err != nil {
		t.Fatal(err)
	}
	if landed {
		t.Fatal("expected not landed")
	}
	if len(notLanded) != 1 || notLanded[0] != "ch-a" {
		t.Fatalf("notLanded: got %v", notLanded)
	}

	// After landing ch-a.
	s.AddVersion("ch-a", 0, "impl", []uint64{1})
	s.UpdateStatus("ch-a", types.ChangeStatusLanded)

	landed, notLanded, err = s.AreDependenciesLanded("ch-b")
	if err != nil {
		t.Fatal(err)
	}
	if !landed {
		t.Fatalf("expected landed, notLanded: %v", notLanded)
	}
}

func TestGetNotFound(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Get("nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent change")
	}
}

func TestUpdateStatusNotFound(t *testing.T) {
	s := newTestStore(t)
	err := s.UpdateStatus("nonexistent", types.ChangeStatusReady)
	if err == nil {
		t.Fatal("expected error for nonexistent change")
	}
}
