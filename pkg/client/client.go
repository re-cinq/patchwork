// Package client provides a Go client for the Patchwork HTTP API.
// It is the primary way agents interact with a Patchwork server programmatically.
package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/re-cinq/patchwork/pkg/types"
)

// Client connects to a Patchwork HTTP API server.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// New creates a new client connected to the given server URL.
func New(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// --- Status ---

// Status returns the server status.
func (c *Client) Status() (map[string]any, error) {
	var result map[string]any
	err := c.get("/api/status", &result)
	return result, err
}

// Head returns the current operation log head.
func (c *Client) Head() (uint64, error) {
	var result map[string]uint64
	if err := c.get("/api/head", &result); err != nil {
		return 0, err
	}
	return result["head"], nil
}

// --- Operations ---

// AppendOp appends an operation to the log.
func (c *Client) AppendOp(op *types.Operation) (*types.Operation, error) {
	var result types.Operation
	err := c.post("/api/ops", op, &result)
	return &result, err
}

// GetOp retrieves a single operation by sequence number.
func (c *Client) GetOp(seq uint64) (*types.Operation, error) {
	var result types.Operation
	err := c.get(fmt.Sprintf("/api/ops/%d", seq), &result)
	return &result, err
}

// ListOps returns all operations.
func (c *Client) ListOps() ([]*types.Operation, error) {
	var result []*types.Operation
	err := c.get("/api/ops", &result)
	return result, err
}

// ListOpsByChange returns operations for a change and version.
func (c *Client) ListOpsByChange(changeID string, version uint32) ([]*types.Operation, error) {
	var result []*types.Operation
	err := c.get(fmt.Sprintf("/api/ops?change_id=%s&version=%d", changeID, version), &result)
	return result, err
}

// ListOpsSince returns all operations after the given sequence.
func (c *Client) ListOpsSince(afterSeq uint64) ([]*types.Operation, error) {
	var result []*types.Operation
	err := c.get(fmt.Sprintf("/api/ops?since=%d", afterSeq), &result)
	return result, err
}

// --- Changes ---

// CreateChange creates a new change.
func (c *Client) CreateChange(id, title, author, target string, deps []string) (*types.Change, error) {
	var result types.Change
	err := c.post("/api/changes", map[string]any{
		"id":           id,
		"title":        title,
		"author":       author,
		"target":       target,
		"dependencies": deps,
	}, &result)
	return &result, err
}

// GetChange retrieves a change by ID.
func (c *Client) GetChange(id string) (*types.Change, error) {
	var result types.Change
	err := c.get("/api/changes/"+id, &result)
	return &result, err
}

// ListChanges returns all changes, optionally filtered by status.
func (c *Client) ListChanges(status string) ([]*types.Change, error) {
	path := "/api/changes"
	if status != "" {
		path += "?status=" + status
	}
	var result []*types.Change
	err := c.get(path, &result)
	return result, err
}

// UpdateChangeStatus updates the status of a change.
func (c *Client) UpdateChangeStatus(id string, status types.ChangeStatus) (*types.Change, error) {
	var result types.Change
	err := c.patch("/api/changes/"+id+"/status", map[string]any{
		"status": status,
	}, &result)
	return &result, err
}

// UpdateMetadata merges metadata into a change.
func (c *Client) UpdateMetadata(id string, meta map[string]any) (*types.Change, error) {
	var result types.Change
	err := c.patch("/api/changes/"+id+"/metadata", meta, &result)
	return &result, err
}

// AddVersion creates a new version of a change.
func (c *Client) AddVersion(changeID string, baseSeq uint64, message string, ops []uint64) (*types.Version, error) {
	var result types.Version
	err := c.post("/api/changes/"+changeID+"/versions", map[string]any{
		"base_seq":   baseSeq,
		"message":    message,
		"operations": ops,
	}, &result)
	return &result, err
}

// --- Views ---

// CreateView creates a new view.
func (c *Client) CreateView(v *types.View) error {
	return c.post("/api/views", v, v)
}

// GetView retrieves a view definition.
func (c *Client) GetView(id string) (*types.View, error) {
	var result types.View
	err := c.get("/api/views/"+id, &result)
	return &result, err
}

// ListViews returns all views, optionally filtered by owner.
func (c *Client) ListViews(owner string) ([]*types.View, error) {
	path := "/api/views"
	if owner != "" {
		path += "?owner=" + owner
	}
	var result []*types.View
	err := c.get(path, &result)
	return result, err
}

// DeleteView removes a view.
func (c *Client) DeleteView(id string) error {
	return c.doRequest("DELETE", "/api/views/"+id, nil, nil)
}

// MaterializeView materializes a view into a file tree.
func (c *Client) MaterializeView(id string) (*types.FileTree, error) {
	var result types.FileTree
	err := c.get("/api/views/"+id+"/tree", &result)
	return &result, err
}

// ReadFile reads a file from a view.
func (c *Client) ReadFile(viewID, path string) ([]byte, error) {
	resp, err := c.httpClient.Get(c.baseURL + "/api/views/" + viewID + "/files/" + path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.readError(resp)
	}

	return io.ReadAll(resp.Body)
}

// --- Workspaces ---

// CreateWorkspace creates a workspace.
func (c *Client) CreateWorkspace(id, changeID, agentID, dir string) (map[string]any, error) {
	var result map[string]any
	err := c.post("/api/workspaces", map[string]any{
		"id":        id,
		"change_id": changeID,
		"agent_id":  agentID,
		"dir":       dir,
	}, &result)
	return result, err
}

// ListWorkspaces returns all active workspaces.
func (c *Client) ListWorkspaces() ([]map[string]any, error) {
	var result []map[string]any
	err := c.get("/api/workspaces", &result)
	return result, err
}

// DestroyWorkspace removes a workspace.
func (c *Client) DestroyWorkspace(id string) error {
	return c.doRequest("DELETE", "/api/workspaces/"+id, nil, nil)
}

// SyncWorkspace syncs a workspace with its view.
func (c *Client) SyncWorkspace(id string) (map[string]any, error) {
	var result map[string]any
	err := c.post("/api/workspaces/"+id+"/sync", nil, &result)
	return result, err
}

// ScanWorkspace scans a workspace for filesystem changes.
func (c *Client) ScanWorkspace(id string) ([]*types.Operation, error) {
	var result []*types.Operation
	err := c.post("/api/workspaces/"+id+"/scan", nil, &result)
	return result, err
}

// --- Queue ---

// Submit adds a change to the submit queue.
func (c *Client) Submit(changeID string) (*types.QueueEntry, error) {
	var result types.QueueEntry
	err := c.post("/api/queue", map[string]string{"change_id": changeID}, &result)
	return &result, err
}

// QueueStatus returns the current queue state.
func (c *Client) QueueStatus() ([]*types.QueueEntry, error) {
	var result []*types.QueueEntry
	err := c.get("/api/queue", &result)
	return result, err
}

// --- Blobs ---

// PutBlob stores content in the blob store and returns the hash.
func (c *Client) PutBlob(content []byte) (string, error) {
	resp, err := c.httpClient.Post(c.baseURL+"/api/blobs", "application/octet-stream", bytes.NewReader(content))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return "", c.readError(resp)
	}

	var result map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	return result["hash"], nil
}

// GetBlob retrieves content from the blob store.
func (c *Client) GetBlob(hash string) ([]byte, error) {
	resp, err := c.httpClient.Get(c.baseURL + "/api/blobs/" + hash)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, c.readError(resp)
	}

	return io.ReadAll(resp.Body)
}

// --- HTTP helpers ---

func (c *Client) get(path string, result any) error {
	return c.doRequest("GET", path, nil, result)
}

func (c *Client) post(path string, body, result any) error {
	return c.doRequest("POST", path, body, result)
}

func (c *Client) patch(path string, body, result any) error {
	return c.doRequest("PATCH", path, body, result)
}

func (c *Client) doRequest(method, path string, body, result any) error {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return c.readError(resp)
	}

	if result != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}

	return nil
}

func (c *Client) readError(resp *http.Response) error {
	var errResp struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&errResp); err != nil {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, errResp.Error)
}
