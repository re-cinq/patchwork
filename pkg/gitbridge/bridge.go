// Package gitbridge provides a Git-compatible interface to Patchwork.
//
// It translates between Git's object model (commits, trees, blobs, refs) and
// Patchwork's operations and changes. This allows humans and Git-based tools
// to interact with Patchwork repositories using standard Git commands.
//
// The bridge creates a virtual Git repository where:
//   - 'main' branch reflects all landed operations
//   - Each open change maps to a branch named 'change/<id>'
//   - 'git push' to change branches creates new operations
//   - 'git pull' on main updates to the latest landed state
package gitbridge

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

// Bridge translates between Git concepts and Patchwork operations.
type Bridge struct {
	srv *server.Server
}

// New creates a Git bridge for a Patchwork server.
func New(srv *server.Server) *Bridge {
	return &Bridge{srv: srv}
}

// GitObject represents a Git object (commit, tree, or blob).
type GitObject struct {
	Type    string // "commit", "tree", "blob"
	Hash    string // SHA-1 hash
	Content []byte // serialized content
}

// GitRef represents a Git ref (branch, tag, etc.).
type GitRef struct {
	Name   string // e.g., "refs/heads/main"
	Target string // commit hash
}

// GitCommit represents a parsed Git commit object.
type GitCommit struct {
	Hash       string
	TreeHash   string
	ParentHash string // single parent for simplicity
	Author     string
	Committer  string
	Message    string
	Timestamp  time.Time

	// Patchwork metadata.
	ChangeID string
	Version  uint32
	Seq      uint64
}

// GitTreeEntry represents an entry in a Git tree object.
type GitTreeEntry struct {
	Mode string // e.g., "100644"
	Name string // filename
	Hash string // blob hash
}

// ListRefs returns all Git refs that map to Patchwork state.
// Main branch points to a synthetic commit representing all landed operations.
// Each open change gets a branch refs/heads/change/<id>.
func (b *Bridge) ListRefs() ([]GitRef, error) {
	var refs []GitRef

	// Main branch — synthetic commit from landed state.
	mainCommit, err := b.buildMainCommit()
	if err != nil {
		return nil, fmt.Errorf("gitbridge: main commit: %w", err)
	}
	refs = append(refs, GitRef{
		Name:   "refs/heads/main",
		Target: mainCommit.Hash,
	})

	// Change branches.
	changes, err := b.srv.ListChanges(nil)
	if err != nil {
		return nil, fmt.Errorf("gitbridge: list changes: %w", err)
	}

	for _, ch := range changes {
		if ch.Status == types.ChangeStatusLanded || ch.Status == types.ChangeStatusAbandoned {
			continue
		}
		commit, err := b.buildChangeCommit(ch)
		if err != nil {
			continue
		}
		refs = append(refs, GitRef{
			Name:   "refs/heads/change/" + ch.ID,
			Target: commit.Hash,
		})
	}

	// HEAD points to main.
	refs = append(refs, GitRef{
		Name:   "HEAD",
		Target: mainCommit.Hash,
	})

	return refs, nil
}

// GetCommit returns a GitCommit for a specific commit hash.
func (b *Bridge) GetCommit(hash string) (*GitCommit, error) {
	// Check if it's the main commit.
	mainCommit, err := b.buildMainCommit()
	if err != nil {
		return nil, err
	}
	if mainCommit.Hash == hash {
		return mainCommit, nil
	}

	// Check change commits.
	changes, err := b.srv.ListChanges(nil)
	if err != nil {
		return nil, err
	}
	for _, ch := range changes {
		if ch.Status == types.ChangeStatusLanded || ch.Status == types.ChangeStatusAbandoned {
			continue
		}
		commit, err := b.buildChangeCommit(ch)
		if err != nil {
			continue
		}
		if commit.Hash == hash {
			return commit, nil
		}
	}

	return nil, fmt.Errorf("gitbridge: commit not found: %s", hash)
}

// GetTree returns tree entries for a specific tree hash.
func (b *Bridge) GetTree(hash string) ([]GitTreeEntry, error) {
	// Main tree.
	mainTree, err := b.buildMainTree()
	if err != nil {
		return nil, err
	}
	mainTreeHash := hashTreeEntries(mainTree)
	if mainTreeHash == hash {
		return mainTree, nil
	}

	// Try change trees.
	changes, err := b.srv.ListChanges(nil)
	if err != nil {
		return nil, err
	}
	for _, ch := range changes {
		if ch.Status == types.ChangeStatusLanded || ch.Status == types.ChangeStatusAbandoned {
			continue
		}
		tree, err := b.buildChangeTree(ch)
		if err != nil {
			continue
		}
		if hashTreeEntries(tree) == hash {
			return tree, nil
		}
	}

	return nil, fmt.Errorf("gitbridge: tree not found: %s", hash)
}

// GetBlob returns blob content from the Patchwork blob store.
func (b *Bridge) GetBlob(hash string) ([]byte, error) {
	// Patchwork uses SHA-256 internally; the git bridge maps
	// blob hashes from SHA-256 to a SHA-1 based lookup.
	// Try a direct lookup first.
	content, err := b.srv.Blobs.Get(hash)
	if err == nil {
		return content, nil
	}
	return nil, fmt.Errorf("gitbridge: blob not found: %s", hash)
}

// ExportChange exports a change as a series of Git patches.
func (b *Bridge) ExportChange(changeID string) ([]Patch, error) {
	ch, err := b.srv.GetChange(changeID)
	if err != nil {
		return nil, fmt.Errorf("gitbridge: get change: %w", err)
	}

	if ch.CurrentVersion == 0 || len(ch.Versions) == 0 {
		return nil, nil
	}

	latestVersion := ch.Versions[len(ch.Versions)-1]
	var patches []Patch

	for _, opSeq := range latestVersion.Operations {
		op, err := b.srv.OpLog.Get(opSeq)
		if err != nil {
			continue
		}

		p := Patch{
			Path:   op.Path,
			OpType: string(op.OpType),
		}

		switch op.OpType {
		case types.OpFileCreate:
			if op.ContentHash != "" {
				content, err := b.srv.Blobs.Get(op.ContentHash)
				if err == nil {
					p.Content = content
				}
			}
		case types.OpFileModify:
			if op.ContentHash != "" {
				content, err := b.srv.Blobs.Get(op.ContentHash)
				if err == nil {
					p.Content = content
				}
			}
		case types.OpFileDelete:
			// no content
		case types.OpFileRename:
			p.OldPath = op.OldPath
		}

		patches = append(patches, p)
	}

	return patches, nil
}

// Patch represents a single file change in Git patch format.
type Patch struct {
	Path    string
	OldPath string
	OpType  string
	Content []byte
}

// ImportCommit takes a set of file changes (as would come from a Git commit)
// and creates corresponding Patchwork operations.
func (b *Bridge) ImportCommit(changeID, agentID string, files map[string][]byte, deleted []string) ([]*types.Operation, error) {
	ch, err := b.srv.GetChange(changeID)
	if err != nil {
		return nil, fmt.Errorf("gitbridge: get change: %w", err)
	}

	head, err := b.srv.Head()
	if err != nil {
		return nil, fmt.Errorf("gitbridge: get head: %w", err)
	}

	// Get current view of main to determine creates vs modifies.
	v := &types.View{
		ID:             "__gitbridge_import__",
		Owner:          "gitbridge",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyLastWrite,
	}
	ft, err := b.srv.Views.MaterializeView(v)
	if err != nil {
		return nil, fmt.Errorf("gitbridge: materialize: %w", err)
	}

	existingFiles := make(map[string]bool)
	for _, entry := range ft.Entries {
		existingFiles[entry.Path] = true
	}

	var ops []*types.Operation

	// Process file changes.
	for path, content := range files {
		contentHash, err := b.srv.Blobs.Put(content)
		if err != nil {
			return nil, fmt.Errorf("gitbridge: store blob for %s: %w", path, err)
		}

		opType := types.OpFileCreate
		if existingFiles[path] {
			opType = types.OpFileModify
		}

		op, err := b.srv.AppendOp(&types.Operation{
			AgentID:     agentID,
			ChangeID:    changeID,
			Version:     ch.CurrentVersion + 1,
			OpType:      opType,
			Path:        path,
			ContentHash: contentHash,
			ParentSeq:   head,
		})
		if err != nil {
			return nil, fmt.Errorf("gitbridge: append op for %s: %w", path, err)
		}
		ops = append(ops, op)
	}

	// Process deletions.
	for _, path := range deleted {
		op, err := b.srv.AppendOp(&types.Operation{
			AgentID:  agentID,
			ChangeID: changeID,
			Version:  ch.CurrentVersion + 1,
			OpType:   types.OpFileDelete,
			Path:     path,
			ParentSeq: head,
		})
		if err != nil {
			return nil, fmt.Errorf("gitbridge: append delete for %s: %w", path, err)
		}
		ops = append(ops, op)
	}

	// Create a new version.
	var opSeqs []uint64
	for _, op := range ops {
		opSeqs = append(opSeqs, op.ID)
	}
	if len(opSeqs) > 0 {
		newHead, _ := b.srv.Head()
		_, err = b.srv.AddVersion(changeID, newHead, "imported from git", opSeqs)
		if err != nil {
			return nil, fmt.Errorf("gitbridge: create version: %w", err)
		}
	}

	return ops, nil
}

// Summary returns a human-readable summary of the bridge state.
func (b *Bridge) Summary() (map[string]any, error) {
	refs, err := b.ListRefs()
	if err != nil {
		return nil, err
	}

	refMap := make(map[string]string)
	for _, ref := range refs {
		if ref.Name != "HEAD" {
			refMap[ref.Name] = ref.Target[:12] // short hash
		}
	}

	return map[string]any{
		"refs":      refMap,
		"ref_count": len(refs) - 1, // exclude HEAD
	}, nil
}

// --- Internal helpers ---

func (b *Bridge) buildMainCommit() (*GitCommit, error) {
	head, err := b.srv.Head()
	if err != nil {
		return nil, err
	}

	mainTree, err := b.buildMainTree()
	if err != nil {
		return nil, err
	}

	treeHash := hashTreeEntries(mainTree)

	commit := &GitCommit{
		TreeHash:  treeHash,
		Author:    "patchwork <patchwork@local>",
		Committer: "patchwork <patchwork@local>",
		Message:   fmt.Sprintf("main at seq %d", head),
		Timestamp: time.Now().UTC(),
		Seq:       head,
	}
	commit.Hash = hashCommit(commit)
	return commit, nil
}

func (b *Bridge) buildChangeCommit(ch *types.Change) (*GitCommit, error) {
	tree, err := b.buildChangeTree(ch)
	if err != nil {
		return nil, err
	}

	mainCommit, err := b.buildMainCommit()
	if err != nil {
		return nil, err
	}

	treeHash := hashTreeEntries(tree)

	commit := &GitCommit{
		TreeHash:   treeHash,
		ParentHash: mainCommit.Hash,
		Author:     ch.Author + " <" + ch.Author + "@patchwork>",
		Committer:  ch.Author + " <" + ch.Author + "@patchwork>",
		Message:    ch.Title,
		Timestamp:  ch.UpdatedAt,
		ChangeID:   ch.ID,
		Version:    ch.CurrentVersion,
	}
	commit.Hash = hashCommit(commit)
	return commit, nil
}

func (b *Bridge) buildMainTree() ([]GitTreeEntry, error) {
	v := &types.View{
		ID:             "__gitbridge_main__",
		Owner:          "gitbridge",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		ConflictPolicy: types.ConflictPolicyLastWrite,
	}

	ft, err := b.srv.Views.MaterializeView(v)
	if err != nil {
		return nil, err
	}

	return fileTreeToGitTree(ft), nil
}

func (b *Bridge) buildChangeTree(ch *types.Change) ([]GitTreeEntry, error) {
	overlays := []types.Overlay{{ChangeID: ch.ID, Version: ch.CurrentVersion}}

	v := &types.View{
		ID:             "__gitbridge_change_" + ch.ID + "__",
		Owner:          "gitbridge",
		Base:           types.ViewBase{Type: types.ViewBaseMainAtLatest},
		Overlays:       overlays,
		ConflictPolicy: types.ConflictPolicyLastWrite,
	}

	ft, err := b.srv.Views.MaterializeView(v)
	if err != nil {
		return nil, err
	}

	return fileTreeToGitTree(ft), nil
}

func fileTreeToGitTree(ft *types.FileTree) []GitTreeEntry {
	var entries []GitTreeEntry
	for _, fe := range ft.Entries {
		entries = append(entries, GitTreeEntry{
			Mode: "100644",
			Name: fe.Path,
			Hash: fe.ContentHash,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return entries
}

func hashTreeEntries(entries []GitTreeEntry) string {
	h := sha1.New()
	for _, e := range entries {
		fmt.Fprintf(h, "%s %s\x00%s", e.Mode, e.Name, e.Hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashCommit(c *GitCommit) string {
	h := sha1.New()
	fmt.Fprintf(h, "tree %s\n", c.TreeHash)
	if c.ParentHash != "" {
		fmt.Fprintf(h, "parent %s\n", c.ParentHash)
	}
	fmt.Fprintf(h, "author %s %d +0000\n", c.Author, c.Timestamp.Unix())
	fmt.Fprintf(h, "committer %s %d +0000\n", c.Committer, c.Timestamp.Unix())
	fmt.Fprintf(h, "\n%s", c.Message)
	if c.ChangeID != "" {
		fmt.Fprintf(h, "\nPatchwork-Change: %s", c.ChangeID)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FormatRef formats a ref line for Git's info/refs protocol.
func FormatRef(ref GitRef) string {
	return ref.Target + "\t" + ref.Name + "\n"
}

// FormatRefs formats all refs in Git's info/refs format.
func FormatRefs(refs []GitRef) string {
	var b strings.Builder
	for _, ref := range refs {
		b.WriteString(FormatRef(ref))
	}
	return b.String()
}
