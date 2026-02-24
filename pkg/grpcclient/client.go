// Package grpcclient provides a Go client for the Patchwork gRPC API.
package grpcclient

import (
	"context"
	"fmt"
	"io"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/re-cinq/patchwork/gen/patchwork/v1"
	"github.com/re-cinq/patchwork/pkg/types"
)

// Client connects to a Patchwork gRPC server.
type Client struct {
	conn   *grpc.ClientConn
	client pb.PatchworkServiceClient
}

// New creates a new gRPC client connected to the given address.
func New(addr string) (*Client, error) {
	conn, err := grpc.NewClient(addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("grpcclient: dial: %w", err)
	}
	return &Client{
		conn:   conn,
		client: pb.NewPatchworkServiceClient(conn),
	}, nil
}

// Close closes the client connection.
func (c *Client) Close() error {
	return c.conn.Close()
}

func (c *Client) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

// --- Status ---

func (c *Client) Status() (map[string]any, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetStatus(ctx, &pb.GetStatusRequest{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"root":        resp.Root,
		"head":        resp.Head,
		"changes":     resp.Changes,
		"views":       resp.Views,
		"workspaces":  resp.Workspaces,
		"queue_depth": resp.QueueDepth,
	}, nil
}

func (c *Client) Head() (uint64, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetHead(ctx, &pb.GetHeadRequest{})
	if err != nil {
		return 0, err
	}
	return resp.Head, nil
}

// --- Operations ---

func (c *Client) AppendOp(op *types.Operation) (*types.Operation, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.AppendOperation(ctx, &pb.AppendOperationRequest{
		Operation: goOperationToProto(op),
	})
	if err != nil {
		return nil, err
	}
	return protoOperationToGo(resp), nil
}

func (c *Client) GetOp(seq uint64) (*types.Operation, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetOperation(ctx, &pb.GetOperationRequest{Seq: seq})
	if err != nil {
		return nil, err
	}
	return protoOperationToGo(resp), nil
}

func (c *Client) ListOps() ([]*types.Operation, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ListOperations(ctx, &pb.ListOperationsRequest{})
	if err != nil {
		return nil, err
	}
	return protoOperationsToGo(resp.Operations), nil
}

func (c *Client) ListOpsByChange(changeID string, version uint32) ([]*types.Operation, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ListOperations(ctx, &pb.ListOperationsRequest{
		ChangeId: changeID,
		Version:  version,
	})
	if err != nil {
		return nil, err
	}
	return protoOperationsToGo(resp.Operations), nil
}

func (c *Client) ListOpsSince(afterSeq uint64) ([]*types.Operation, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ListOperations(ctx, &pb.ListOperationsRequest{Since: afterSeq})
	if err != nil {
		return nil, err
	}
	return protoOperationsToGo(resp.Operations), nil
}

// --- Changes ---

func (c *Client) CreateChange(id, title, author, target string, deps []string) (*types.Change, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.CreateChange(ctx, &pb.CreateChangeRequest{
		Id:           id,
		Title:        title,
		Author:       author,
		Target:       target,
		Dependencies: deps,
	})
	if err != nil {
		return nil, err
	}
	return protoChangeToGo(resp), nil
}

func (c *Client) GetChange(id string) (*types.Change, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetChange(ctx, &pb.GetChangeRequest{Id: id})
	if err != nil {
		return nil, err
	}
	return protoChangeToGo(resp), nil
}

func (c *Client) ListChanges(status string) ([]*types.Change, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ListChanges(ctx, &pb.ListChangesRequest{Status: status})
	if err != nil {
		return nil, err
	}
	result := make([]*types.Change, len(resp.Changes))
	for i, ch := range resp.Changes {
		result[i] = protoChangeToGo(ch)
	}
	return result, nil
}

func (c *Client) UpdateChangeStatus(id string, st types.ChangeStatus) (*types.Change, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.UpdateChangeStatus(ctx, &pb.UpdateChangeStatusRequest{
		Id:     id,
		Status: goChangeStatusToProto(st),
	})
	if err != nil {
		return nil, err
	}
	return protoChangeToGo(resp), nil
}

func (c *Client) UpdateMetadata(id string, meta map[string]any) (*types.Change, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	pbMeta, err := structpb.NewStruct(meta)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.UpdateChangeMetadata(ctx, &pb.UpdateChangeMetadataRequest{
		Id:       id,
		Metadata: pbMeta,
	})
	if err != nil {
		return nil, err
	}
	return protoChangeToGo(resp), nil
}

func (c *Client) AddVersion(changeID string, baseSeq uint64, message string, ops []uint64) (*types.Version, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.AddVersion(ctx, &pb.AddVersionRequest{
		ChangeId:   changeID,
		BaseSeq:    baseSeq,
		Message:    message,
		Operations: ops,
	})
	if err != nil {
		return nil, err
	}
	return protoVersionToGo(resp), nil
}

// --- Views ---

func (c *Client) CreateView(v *types.View) error {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.CreateView(ctx, &pb.CreateViewRequest{
		View: goViewToProto(v),
	})
	if err != nil {
		return err
	}
	// Update the view in place with server-side values.
	v.ID = resp.Id
	return nil
}

func (c *Client) GetView(id string) (*types.View, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetView(ctx, &pb.GetViewRequest{Id: id})
	if err != nil {
		return nil, err
	}
	return protoViewToGo(resp), nil
}

func (c *Client) ListViews(owner string) ([]*types.View, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ListViews(ctx, &pb.ListViewsRequest{Owner: owner})
	if err != nil {
		return nil, err
	}
	result := make([]*types.View, len(resp.Views))
	for i, v := range resp.Views {
		result[i] = protoViewToGo(v)
	}
	return result, nil
}

func (c *Client) DeleteView(id string) error {
	ctx, cancel := c.ctx()
	defer cancel()
	_, err := c.client.DeleteView(ctx, &pb.DeleteViewRequest{Id: id})
	return err
}

func (c *Client) MaterializeView(id string) (*types.FileTree, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.MaterializeView(ctx, &pb.MaterializeViewRequest{Id: id})
	if err != nil {
		return nil, err
	}
	return protoFileTreeToGo(resp), nil
}

func (c *Client) ReadFile(viewID, path string) ([]byte, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ReadFile(ctx, &pb.ReadFileRequest{
		ViewId: viewID,
		Path:   path,
	})
	if err != nil {
		return nil, err
	}
	return resp.Content, nil
}

// --- Workspaces ---

func (c *Client) CreateWorkspace(id, changeID, agentID, dir string) (map[string]any, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.CreateWorkspace(ctx, &pb.CreateWorkspaceRequest{
		Id:       id,
		ChangeId: changeID,
		AgentId:  agentID,
		Dir:      dir,
	})
	if err != nil {
		return nil, err
	}
	return workspaceStatusToMap(resp), nil
}

func (c *Client) ListWorkspaces() ([]map[string]any, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ListWorkspaces(ctx, &pb.ListWorkspacesRequest{})
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, len(resp.Workspaces))
	for i, ws := range resp.Workspaces {
		result[i] = workspaceStatusToMap(ws)
	}
	return result, nil
}

func (c *Client) DestroyWorkspace(id string) error {
	ctx, cancel := c.ctx()
	defer cancel()
	_, err := c.client.DestroyWorkspace(ctx, &pb.DestroyWorkspaceRequest{Id: id})
	return err
}

func (c *Client) SyncWorkspace(id string) (map[string]any, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.SyncWorkspace(ctx, &pb.SyncWorkspaceRequest{Id: id})
	if err != nil {
		return nil, err
	}
	return workspaceStatusToMap(resp), nil
}

func (c *Client) ScanWorkspace(id string) ([]*types.Operation, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.ScanWorkspace(ctx, &pb.ScanWorkspaceRequest{Id: id})
	if err != nil {
		return nil, err
	}
	return protoOperationsToGo(resp.Operations), nil
}

// --- Queue ---

func (c *Client) Submit(changeID string) (*types.QueueEntry, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.Submit(ctx, &pb.SubmitRequest{ChangeId: changeID})
	if err != nil {
		return nil, err
	}
	return protoQueueEntryToGo(resp), nil
}

func (c *Client) QueueStatus() ([]*types.QueueEntry, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetQueueStatus(ctx, &pb.GetQueueStatusRequest{})
	if err != nil {
		return nil, err
	}
	result := make([]*types.QueueEntry, len(resp.Entries))
	for i, e := range resp.Entries {
		result[i] = protoQueueEntryToGo(e)
	}
	return result, nil
}

// --- Blobs ---

func (c *Client) PutBlob(content []byte) (string, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.PutBlob(ctx, &pb.PutBlobRequest{Content: content})
	if err != nil {
		return "", err
	}
	return resp.Hash, nil
}

func (c *Client) GetBlob(hash string) ([]byte, error) {
	ctx, cancel := c.ctx()
	defer cancel()
	resp, err := c.client.GetBlob(ctx, &pb.GetBlobRequest{Hash: hash})
	if err != nil {
		return nil, err
	}
	return resp.Content, nil
}

// --- Events ---

// StreamEvents opens a server-streaming connection for real-time events.
// The returned channel will be closed when the stream ends or context is cancelled.
func (c *Client) StreamEvents(ctx context.Context, eventTypes []types.EventType) (<-chan types.Event, error) {
	var pbTypes []pb.EventType
	for _, t := range eventTypes {
		pbTypes = append(pbTypes, goEventTypeToProto(t))
	}

	stream, err := c.client.StreamEvents(ctx, &pb.StreamEventsRequest{Types: pbTypes})
	if err != nil {
		return nil, err
	}

	ch := make(chan types.Event, 100)
	go func() {
		defer close(ch)
		for {
			event, err := stream.Recv()
			if err == io.EOF {
				return
			}
			if err != nil {
				return
			}
			goEvent := types.Event{
				Type:      protoEventTypeToGo(event.Type),
				Timestamp: event.Timestamp.AsTime(),
			}
			if event.Data != nil {
				goEvent.Data = event.Data.AsMap()
			}
			select {
			case ch <- goEvent:
			case <-ctx.Done():
				return
			}
		}
	}()

	return ch, nil
}

// --- Type Conversions: Proto → Go ---

func protoOperationToGo(p *pb.Operation) *types.Operation {
	op := &types.Operation{
		ID:          p.Id,
		AgentID:     p.AgentId,
		ChangeID:    p.ChangeId,
		Version:     p.Version,
		OpType:      protoOpTypeToGo(p.OpType),
		Path:        p.Path,
		ContentHash: p.ContentHash,
		DiffHash:    p.DiffHash,
		OldPath:     p.OldPath,
		ParentSeq:   p.ParentSeq,
	}
	if p.Timestamp != nil {
		op.Timestamp = p.Timestamp.AsTime()
	}
	if p.Metadata != nil {
		op.Metadata = p.Metadata.AsMap()
	}
	return op
}

func protoOperationsToGo(ops []*pb.Operation) []*types.Operation {
	result := make([]*types.Operation, len(ops))
	for i, op := range ops {
		result[i] = protoOperationToGo(op)
	}
	return result
}

func protoChangeToGo(p *pb.Change) *types.Change {
	ch := &types.Change{
		ID:             p.Id,
		Title:          p.Title,
		Author:         p.Author,
		Target:         p.Target,
		Status:         protoChangeStatusToGo(p.Status),
		CurrentVersion: p.CurrentVersion,
		Dependencies:   p.Dependencies,
	}
	if p.CreatedAt != nil {
		ch.CreatedAt = p.CreatedAt.AsTime()
	}
	if p.UpdatedAt != nil {
		ch.UpdatedAt = p.UpdatedAt.AsTime()
	}
	if p.Metadata != nil {
		ch.Metadata = p.Metadata.AsMap()
	}
	for _, v := range p.Versions {
		ch.Versions = append(ch.Versions, *protoVersionToGo(v))
	}
	return ch
}

func protoVersionToGo(p *pb.Version) *types.Version {
	v := &types.Version{
		Number:     p.Number,
		Operations: p.Operations,
		BaseSeq:    p.BaseSeq,
		Message:    p.Message,
	}
	if p.CreatedAt != nil {
		v.CreatedAt = p.CreatedAt.AsTime()
	}
	if p.TestResult != nil {
		v.TestResult = &types.TestResult{
			Status: protoTestStatusToGo(p.TestResult.Status),
			Output: p.TestResult.Output,
		}
		if p.TestResult.StartAt != nil {
			v.TestResult.StartAt = p.TestResult.StartAt.AsTime()
		}
		if p.TestResult.EndAt != nil {
			v.TestResult.EndAt = p.TestResult.EndAt.AsTime()
		}
	}
	return v
}

func protoViewToGo(p *pb.View) *types.View {
	v := &types.View{
		ID:             p.Id,
		Owner:          p.Owner,
		ConflictPolicy: protoConflictPolicyToGo(p.ConflictPolicy),
	}
	if p.Base != nil {
		v.Base = types.ViewBase{
			Type: protoViewBaseTypeToGo(p.Base.Type),
			Seq:  p.Base.Seq,
		}
	}
	for _, o := range p.Overlays {
		v.Overlays = append(v.Overlays, types.Overlay{
			ChangeID: o.ChangeId,
			Version:  o.Version,
			Pin:      o.Pin,
		})
	}
	return v
}

func protoFileTreeToGo(p *pb.FileTree) *types.FileTree {
	ft := &types.FileTree{
		ViewID:  p.ViewId,
		Seq:     p.Seq,
		Entries: make([]types.FileEntry, len(p.Entries)),
	}
	for i, e := range p.Entries {
		ft.Entries[i] = types.FileEntry{
			Path:        e.Path,
			ContentHash: e.ContentHash,
			IsConflict:  e.IsConflict,
		}
		if e.ConflictInfo != nil {
			ft.Entries[i].ConflictInfo = &types.ConflictEvent{
				Type:            e.ConflictInfo.Type,
				Path:            e.ConflictInfo.Path,
				YourChange:      e.ConflictInfo.YourChange,
				YourVersion:     e.ConflictInfo.YourVersion,
				ConflictingOp:   e.ConflictInfo.ConflictingOp,
				BaseContent:     e.ConflictInfo.BaseContent,
				YourContent:     e.ConflictInfo.YourContent,
				TheirContent:    e.ConflictInfo.TheirContent,
				ConflictMarkers: e.ConflictInfo.ConflictMarkers,
			}
		}
	}
	return ft
}

func protoQueueEntryToGo(p *pb.QueueEntry) *types.QueueEntry {
	e := &types.QueueEntry{
		ChangeID:   p.ChangeId,
		Version:    p.Version,
		TestStatus: protoTestStatusToGo(p.TestStatus),
		Position:   int(p.Position),
	}
	if p.EnteredAt != nil {
		e.EnteredAt = p.EnteredAt.AsTime()
	}
	return e
}

func workspaceStatusToMap(ws *pb.WorkspaceStatus) map[string]any {
	return map[string]any{
		"id":         ws.Id,
		"dir":        ws.Dir,
		"change_id":  ws.ChangeId,
		"view_id":    ws.ViewId,
		"agent_id":   ws.AgentId,
		"version":    ws.Version,
		"file_count": ws.FileCount,
		"watching":   ws.Watching,
		"auto_sync":  ws.AutoSync,
	}
}

// --- Type Conversions: Go → Proto ---

func goOperationToProto(op *types.Operation) *pb.Operation {
	p := &pb.Operation{
		Id:          op.ID,
		AgentId:     op.AgentID,
		ChangeId:    op.ChangeID,
		Version:     op.Version,
		OpType:      goOpTypeToProto(op.OpType),
		Path:        op.Path,
		ContentHash: op.ContentHash,
		DiffHash:    op.DiffHash,
		OldPath:     op.OldPath,
		ParentSeq:   op.ParentSeq,
	}
	if !op.Timestamp.IsZero() {
		p.Timestamp = timestamppb.New(op.Timestamp)
	}
	if op.Metadata != nil {
		p.Metadata, _ = structpb.NewStruct(op.Metadata)
	}
	return p
}

func goViewToProto(v *types.View) *pb.View {
	p := &pb.View{
		Id:             v.ID,
		Owner:          v.Owner,
		ConflictPolicy: goConflictPolicyToProto(v.ConflictPolicy),
		Base: &pb.ViewBase{
			Type: goViewBaseTypeToProto(v.Base.Type),
			Seq:  v.Base.Seq,
		},
	}
	for _, o := range v.Overlays {
		p.Overlays = append(p.Overlays, &pb.Overlay{
			ChangeId: o.ChangeID,
			Version:  o.Version,
			Pin:      o.Pin,
		})
	}
	return p
}

// --- Enum Conversions ---

func protoOpTypeToGo(t pb.OpType) types.OpType {
	switch t {
	case pb.OpType_OP_TYPE_CREATE:
		return types.OpFileCreate
	case pb.OpType_OP_TYPE_MODIFY:
		return types.OpFileModify
	case pb.OpType_OP_TYPE_DELETE:
		return types.OpFileDelete
	case pb.OpType_OP_TYPE_RENAME:
		return types.OpFileRename
	case pb.OpType_OP_TYPE_COPY:
		return types.OpFileCopy
	default:
		return types.OpFileCreate
	}
}

func protoChangeStatusToGo(s pb.ChangeStatus) types.ChangeStatus {
	switch s {
	case pb.ChangeStatus_CHANGE_STATUS_DRAFT:
		return types.ChangeStatusDraft
	case pb.ChangeStatus_CHANGE_STATUS_READY:
		return types.ChangeStatusReady
	case pb.ChangeStatus_CHANGE_STATUS_TESTING:
		return types.ChangeStatusTesting
	case pb.ChangeStatus_CHANGE_STATUS_LANDED:
		return types.ChangeStatusLanded
	case pb.ChangeStatus_CHANGE_STATUS_ABANDONED:
		return types.ChangeStatusAbandoned
	default:
		return types.ChangeStatusDraft
	}
}

func protoTestStatusToGo(s pb.TestStatus) types.TestStatus {
	switch s {
	case pb.TestStatus_TEST_STATUS_PENDING:
		return types.TestStatusPending
	case pb.TestStatus_TEST_STATUS_RUNNING:
		return types.TestStatusRunning
	case pb.TestStatus_TEST_STATUS_PASSED:
		return types.TestStatusPassed
	case pb.TestStatus_TEST_STATUS_FAILED:
		return types.TestStatusFailed
	default:
		return types.TestStatusPending
	}
}

func protoConflictPolicyToGo(p pb.ConflictPolicy) types.ConflictPolicy {
	switch p {
	case pb.ConflictPolicy_CONFLICT_POLICY_WARN:
		return types.ConflictPolicyWarn
	case pb.ConflictPolicy_CONFLICT_POLICY_LAST_WRITE:
		return types.ConflictPolicyLastWrite
	case pb.ConflictPolicy_CONFLICT_POLICY_MANUAL:
		return types.ConflictPolicyManual
	default:
		return types.ConflictPolicyWarn
	}
}

func protoViewBaseTypeToGo(t pb.ViewBaseType) types.ViewBaseType {
	switch t {
	case pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_SEQ:
		return types.ViewBaseMainAtSeq
	case pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_LATEST:
		return types.ViewBaseMainAtLatest
	default:
		return types.ViewBaseMainAtLatest
	}
}

func protoEventTypeToGo(t pb.EventType) types.EventType {
	switch t {
	case pb.EventType_EVENT_TYPE_OP_APPENDED:
		return types.EventOpAppended
	case pb.EventType_EVENT_TYPE_CHANGE_LANDED:
		return types.EventChangeLanded
	case pb.EventType_EVENT_TYPE_CONFLICT_DETECTED:
		return types.EventConflictDetected
	case pb.EventType_EVENT_TYPE_TEST_RESULT:
		return types.EventTestResult
	case pb.EventType_EVENT_TYPE_QUEUE_POSITION:
		return types.EventQueuePosition
	default:
		return types.EventOpAppended
	}
}

func goOpTypeToProto(t types.OpType) pb.OpType {
	switch t {
	case types.OpFileCreate:
		return pb.OpType_OP_TYPE_CREATE
	case types.OpFileModify:
		return pb.OpType_OP_TYPE_MODIFY
	case types.OpFileDelete:
		return pb.OpType_OP_TYPE_DELETE
	case types.OpFileRename:
		return pb.OpType_OP_TYPE_RENAME
	case types.OpFileCopy:
		return pb.OpType_OP_TYPE_COPY
	default:
		return pb.OpType_OP_TYPE_UNSPECIFIED
	}
}

func goChangeStatusToProto(s types.ChangeStatus) pb.ChangeStatus {
	switch s {
	case types.ChangeStatusDraft:
		return pb.ChangeStatus_CHANGE_STATUS_DRAFT
	case types.ChangeStatusReady:
		return pb.ChangeStatus_CHANGE_STATUS_READY
	case types.ChangeStatusTesting:
		return pb.ChangeStatus_CHANGE_STATUS_TESTING
	case types.ChangeStatusLanded:
		return pb.ChangeStatus_CHANGE_STATUS_LANDED
	case types.ChangeStatusAbandoned:
		return pb.ChangeStatus_CHANGE_STATUS_ABANDONED
	default:
		return pb.ChangeStatus_CHANGE_STATUS_UNSPECIFIED
	}
}

func goConflictPolicyToProto(p types.ConflictPolicy) pb.ConflictPolicy {
	switch p {
	case types.ConflictPolicyWarn:
		return pb.ConflictPolicy_CONFLICT_POLICY_WARN
	case types.ConflictPolicyLastWrite:
		return pb.ConflictPolicy_CONFLICT_POLICY_LAST_WRITE
	case types.ConflictPolicyManual:
		return pb.ConflictPolicy_CONFLICT_POLICY_MANUAL
	default:
		return pb.ConflictPolicy_CONFLICT_POLICY_UNSPECIFIED
	}
}

func goViewBaseTypeToProto(t types.ViewBaseType) pb.ViewBaseType {
	switch t {
	case types.ViewBaseMainAtSeq:
		return pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_SEQ
	case types.ViewBaseMainAtLatest:
		return pb.ViewBaseType_VIEW_BASE_TYPE_MAIN_AT_LATEST
	default:
		return pb.ViewBaseType_VIEW_BASE_TYPE_UNSPECIFIED
	}
}

func goEventTypeToProto(t types.EventType) pb.EventType {
	switch t {
	case types.EventOpAppended:
		return pb.EventType_EVENT_TYPE_OP_APPENDED
	case types.EventChangeLanded:
		return pb.EventType_EVENT_TYPE_CHANGE_LANDED
	case types.EventConflictDetected:
		return pb.EventType_EVENT_TYPE_CONFLICT_DETECTED
	case types.EventTestResult:
		return pb.EventType_EVENT_TYPE_TEST_RESULT
	case types.EventQueuePosition:
		return pb.EventType_EVENT_TYPE_QUEUE_POSITION
	default:
		return pb.EventType_EVENT_TYPE_UNSPECIFIED
	}
}
