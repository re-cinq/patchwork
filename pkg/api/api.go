// Package api provides an HTTP/JSON API server for Patchwork.
// It exposes all operations, changes, views, workspaces, and submit queue
// functionality over REST endpoints, plus SSE for real-time event streaming.
package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/re-cinq/patchwork/pkg/gitbridge"
	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

// Handler creates an HTTP handler for the Patchwork API.
type Handler struct {
	srv    *server.Server
	bridge *gitbridge.Bridge
	mux    *http.ServeMux
}

// NewHandler creates a new API handler wrapping the given server.
func NewHandler(srv *server.Server) *Handler {
	h := &Handler{
		srv:    srv,
		bridge: gitbridge.New(srv),
		mux:    http.NewServeMux(),
	}
	h.registerRoutes()
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Add CORS headers for broad compatibility.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	h.mux.ServeHTTP(w, r)
}

func (h *Handler) registerRoutes() {
	// Status
	h.mux.HandleFunc("GET /api/status", h.handleStatus)

	// Operations
	h.mux.HandleFunc("POST /api/ops", h.handleAppendOp)
	h.mux.HandleFunc("GET /api/ops/{seq}", h.handleGetOp)
	h.mux.HandleFunc("GET /api/ops", h.handleListOps)
	h.mux.HandleFunc("GET /api/head", h.handleHead)

	// Changes
	h.mux.HandleFunc("POST /api/changes", h.handleCreateChange)
	h.mux.HandleFunc("GET /api/changes", h.handleListChanges)
	h.mux.HandleFunc("GET /api/changes/{id}", h.handleGetChange)
	h.mux.HandleFunc("PATCH /api/changes/{id}/status", h.handleUpdateChangeStatus)
	h.mux.HandleFunc("PATCH /api/changes/{id}/metadata", h.handleUpdateMetadata)
	h.mux.HandleFunc("POST /api/changes/{id}/versions", h.handleAddVersion)

	// Views
	h.mux.HandleFunc("POST /api/views", h.handleCreateView)
	h.mux.HandleFunc("GET /api/views", h.handleListViews)
	h.mux.HandleFunc("GET /api/views/{id}", h.handleGetView)
	h.mux.HandleFunc("DELETE /api/views/{id}", h.handleDeleteView)
	h.mux.HandleFunc("GET /api/views/{id}/tree", h.handleMaterializeView)
	h.mux.HandleFunc("GET /api/views/{id}/files/{path...}", h.handleReadFile)

	// Workspaces
	h.mux.HandleFunc("POST /api/workspaces", h.handleCreateWorkspace)
	h.mux.HandleFunc("GET /api/workspaces", h.handleListWorkspaces)
	h.mux.HandleFunc("GET /api/workspaces/{id}", h.handleGetWorkspace)
	h.mux.HandleFunc("DELETE /api/workspaces/{id}", h.handleDestroyWorkspace)
	h.mux.HandleFunc("POST /api/workspaces/{id}/sync", h.handleSyncWorkspace)
	h.mux.HandleFunc("POST /api/workspaces/{id}/scan", h.handleScanWorkspace)

	// Queue
	h.mux.HandleFunc("POST /api/queue", h.handleSubmit)
	h.mux.HandleFunc("GET /api/queue", h.handleQueueStatus)

	// Blobs
	h.mux.HandleFunc("POST /api/blobs", h.handlePutBlob)
	h.mux.HandleFunc("GET /api/blobs/{hash}", h.handleGetBlob)

	// Rebase
	h.mux.HandleFunc("POST /api/changes/{id}/rebase", h.handleRebase)
	h.mux.HandleFunc("GET /api/changes/{id}/conflicts", h.handleCheckConflicts)

	// Git bridge
	h.mux.HandleFunc("GET /api/git/refs", h.handleGitRefs)
	h.mux.HandleFunc("GET /api/git/summary", h.handleGitSummary)
	h.mux.HandleFunc("GET /api/git/export/{id}", h.handleGitExport)
	h.mux.HandleFunc("POST /api/git/import/{id}", h.handleGitImport)

	// Events (SSE)
	h.mux.HandleFunc("GET /api/events", h.handleEvents)
}

// --- Status ---

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.srv.Status())
}

// --- Operations ---

func (h *Handler) handleAppendOp(w http.ResponseWriter, r *http.Request) {
	var op types.Operation
	if err := readJSON(r, &op); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := h.srv.AppendOp(&op)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (h *Handler) handleGetOp(w http.ResponseWriter, r *http.Request) {
	seq, err := strconv.ParseUint(r.PathValue("seq"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid seq")
		return
	}
	op, err := h.srv.OpLog.Get(seq)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, op)
}

func (h *Handler) handleListOps(w http.ResponseWriter, r *http.Request) {
	changeID := r.URL.Query().Get("change_id")
	path := r.URL.Query().Get("path")
	sinceStr := r.URL.Query().Get("since")

	if changeID != "" {
		version := uint32(1)
		if v := r.URL.Query().Get("version"); v != "" {
			if parsed, err := strconv.ParseUint(v, 10, 32); err == nil {
				version = uint32(parsed)
			}
		}
		ops, err := h.srv.OpLog.GetByChange(changeID, version)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ops)
		return
	}

	if path != "" {
		ops, err := h.srv.OpLog.GetByPath(path)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ops)
		return
	}

	if sinceStr != "" {
		since, err := strconv.ParseUint(sinceStr, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid since")
			return
		}
		ops, err := h.srv.OpLog.GetSince(since)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ops)
		return
	}

	// Default: return all ops.
	head, _ := h.srv.Head()
	if head == 0 {
		writeJSON(w, http.StatusOK, []*types.Operation{})
		return
	}
	ops, err := h.srv.OpLog.GetRange(1, head)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ops)
}

func (h *Handler) handleHead(w http.ResponseWriter, r *http.Request) {
	head, err := h.srv.Head()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]uint64{"head": head})
}

// --- Changes ---

type createChangeRequest struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Author       string   `json:"author"`
	Target       string   `json:"target"`
	Dependencies []string `json:"dependencies,omitempty"`
}

func (h *Handler) handleCreateChange(w http.ResponseWriter, r *http.Request) {
	var req createChangeRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ch, err := h.srv.CreateChange(req.ID, req.Title, req.Author, req.Target, req.Dependencies)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ch)
}

func (h *Handler) handleListChanges(w http.ResponseWriter, r *http.Request) {
	var statusFilter *types.ChangeStatus
	if s := r.URL.Query().Get("status"); s != "" {
		status := types.ChangeStatus(s)
		statusFilter = &status
	}
	changes, err := h.srv.ListChanges(statusFilter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if changes == nil {
		changes = []*types.Change{}
	}
	writeJSON(w, http.StatusOK, changes)
}

func (h *Handler) handleGetChange(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ch, err := h.srv.GetChange(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

type updateStatusRequest struct {
	Status types.ChangeStatus `json:"status"`
}

func (h *Handler) handleUpdateChangeStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updateStatusRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.srv.UpdateChangeStatus(id, req.Status); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ch, _ := h.srv.GetChange(id)
	writeJSON(w, http.StatusOK, ch)
}

func (h *Handler) handleUpdateMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var meta map[string]any
	if err := readJSON(r, &meta); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.srv.Changes.UpdateMetadata(id, meta); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ch, _ := h.srv.GetChange(id)
	writeJSON(w, http.StatusOK, ch)
}

type addVersionRequest struct {
	BaseSeq    uint64   `json:"base_seq"`
	Message    string   `json:"message"`
	Operations []uint64 `json:"operations"`
}

func (h *Handler) handleAddVersion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req addVersionRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	v, err := h.srv.AddVersion(id, req.BaseSeq, req.Message, req.Operations)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

// --- Views ---

func (h *Handler) handleCreateView(w http.ResponseWriter, r *http.Request) {
	var v types.View
	if err := readJSON(r, &v); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.srv.CreateView(&v); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (h *Handler) handleListViews(w http.ResponseWriter, r *http.Request) {
	owner := r.URL.Query().Get("owner")
	views, err := h.srv.Views.ListViews(owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if views == nil {
		views = []*types.View{}
	}
	writeJSON(w, http.StatusOK, views)
}

func (h *Handler) handleGetView(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v, err := h.srv.GetView(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) handleDeleteView(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.srv.Views.DeleteView(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleMaterializeView(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ft, err := h.srv.MaterializeView(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ft)
}

func (h *Handler) handleReadFile(w http.ResponseWriter, r *http.Request) {
	viewID := r.PathValue("id")
	path := r.PathValue("path")
	if path == "" {
		writeError(w, http.StatusBadRequest, "path required")
		return
	}

	content, err := h.srv.ReadFile(viewID, path)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	w.Write(content)
}

// --- Workspaces ---

type createWorkspaceRequest struct {
	ID       string `json:"id"`
	ChangeID string `json:"change_id"`
	AgentID  string `json:"agent_id"`
	Dir      string `json:"dir"`
}

func (h *Handler) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	var req createWorkspaceRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ws, err := h.srv.CreateWorkspace(req.ID, req.ChangeID, req.AgentID, req.Dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ws.Status())
}

func (h *Handler) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	workspaces := h.srv.ListWorkspaces()
	var result []map[string]any
	for _, ws := range workspaces {
		result = append(result, ws.Status())
	}
	if result == nil {
		result = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ws, ok := h.srv.GetWorkspace(id)
	if !ok {
		writeError(w, http.StatusNotFound, "workspace not found: "+id)
		return
	}
	writeJSON(w, http.StatusOK, ws.Status())
}

func (h *Handler) handleDestroyWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.srv.DestroyWorkspace(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleSyncWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ws, ok := h.srv.GetWorkspace(id)
	if !ok {
		writeError(w, http.StatusNotFound, "workspace not found: "+id)
		return
	}
	if err := ws.Sync(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ws.Status())
}

func (h *Handler) handleScanWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ws, ok := h.srv.GetWorkspace(id)
	if !ok {
		writeError(w, http.StatusNotFound, "workspace not found: "+id)
		return
	}
	ops, err := ws.ScanAndCapture()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ops)
}

// --- Queue ---

type submitRequest struct {
	ChangeID string `json:"change_id"`
}

func (h *Handler) handleSubmit(w http.ResponseWriter, r *http.Request) {
	var req submitRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entry, err := h.srv.Submit(req.ChangeID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (h *Handler) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	entries := h.srv.GetQueueStatus()
	if entries == nil {
		entries = []*types.QueueEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

// --- Blobs ---

func (h *Handler) handlePutBlob(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 100*1024*1024)) // 100MB max
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	hash, err := h.srv.Blobs.Put(data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"hash": hash})
}

func (h *Handler) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	data, err := h.srv.Blobs.Get(hash)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// --- Rebase ---

func (h *Handler) handleRebase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	result, err := h.srv.RebaseChange(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	resp := map[string]any{
		"original_count": len(result.OriginalOps),
		"rebased_count":  len(result.RebasedOps),
		"conflict_count": len(result.Conflicts),
	}
	if len(result.Conflicts) > 0 {
		var conflicts []map[string]any
		for _, c := range result.Conflicts {
			conflicts = append(conflicts, map[string]any{
				"path":    c.Path,
				"message": c.Message,
			})
		}
		resp["conflicts"] = conflicts
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleCheckConflicts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	conflicts, err := h.srv.CheckConflicts(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var result []map[string]any
	for _, c := range conflicts {
		result = append(result, map[string]any{
			"path":    c.Path,
			"message": c.Message,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"change_id": id,
		"conflicts": result,
		"count":     len(conflicts),
	})
}

// --- Git Bridge ---

func (h *Handler) handleGitRefs(w http.ResponseWriter, r *http.Request) {
	refs, err := h.bridge.ListRefs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Return as Git info/refs format if requested, else JSON.
	if r.URL.Query().Get("format") == "git" {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(gitbridge.FormatRefs(refs)))
		return
	}

	writeJSON(w, http.StatusOK, refs)
}

func (h *Handler) handleGitSummary(w http.ResponseWriter, r *http.Request) {
	summary, err := h.bridge.Summary()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (h *Handler) handleGitExport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	patches, err := h.bridge.ExportChange(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var result []map[string]any
	for _, p := range patches {
		entry := map[string]any{
			"path":    p.Path,
			"op_type": p.OpType,
		}
		if p.OldPath != "" {
			entry["old_path"] = p.OldPath
		}
		if p.Content != nil {
			entry["content_size"] = len(p.Content)
		}
		result = append(result, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"change_id": id,
		"patches":   result,
		"count":     len(patches),
	})
}

func (h *Handler) handleGitImport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req struct {
		AgentID string            `json:"agent_id"`
		Files   map[string]string `json:"files"`   // path → base64 or plain content
		Deleted []string          `json:"deleted"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.AgentID == "" {
		req.AgentID = "git-import"
	}

	files := make(map[string][]byte)
	for path, content := range req.Files {
		files[path] = []byte(content)
	}

	ops, err := h.bridge.ImportCommit(id, req.AgentID, files, req.Deleted)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"change_id":  id,
		"operations": len(ops),
	})
}

// --- Events (SSE) ---

func (h *Handler) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	// Parse optional type filter.
	var filterTypes []types.EventType
	if typeStr := r.URL.Query().Get("types"); typeStr != "" {
		for _, t := range strings.Split(typeStr, ",") {
			filterTypes = append(filterTypes, types.EventType(strings.TrimSpace(t)))
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Subscribe to the event bus.
	ch, cancel := h.srv.Events.Channel(filterTypes, 100)
	defer cancel()

	// Send a heartbeat every 15 seconds to keep connection alive.
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-ch:
			data, err := json.Marshal(event)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

// --- Helpers ---

func readJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return fmt.Errorf("empty request body")
	}
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
