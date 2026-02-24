// Package grpcapi provides a gRPC server for the Patchwork version control system.
package grpcapi

import (
	"context"
	"fmt"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/re-cinq/patchwork/gen/patchwork/v1"
	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

// Server implements the PatchworkService gRPC interface.
type Server struct {
	pb.UnimplementedPatchworkServiceServer
	srv *server.Server
}

// New creates a new gRPC server wrapping the given Patchwork server.
func New(srv *server.Server) *Server {
	return &Server{srv: srv}
}

// ListenAndServe starts the gRPC server on the given address.
func (s *Server) ListenAndServe(addr string) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("grpcapi: listen: %w", err)
	}
	gs := grpc.NewServer()
	pb.RegisterPatchworkServiceServer(gs, s)
	return gs.Serve(lis)
}

// Register registers this server with a gRPC server instance.
func (s *Server) Register(gs *grpc.Server) {
	pb.RegisterPatchworkServiceServer(gs, s)
}

// --- Status ---

func (s *Server) GetStatus(_ context.Context, _ *pb.GetStatusRequest) (*pb.GetStatusResponse, error) {
	st := s.srv.Status()
	return &pb.GetStatusResponse{
		Root:       strFromAny(st["root"]),
		Head:       uint64FromAny(st["head"]),
		Changes:    int32FromAny(st["changes"]),
		Views:      int32FromAny(st["views"]),
		Workspaces: int32FromAny(st["workspaces"]),
		QueueDepth: int32FromAny(st["queue_depth"]),
	}, nil
}

// --- Operations ---

func (s *Server) AppendOperation(_ context.Context, req *pb.AppendOperationRequest) (*pb.Operation, error) {
	if req.Operation == nil {
		return nil, status.Error(codes.InvalidArgument, "operation is required")
	}
	op := protoToOperation(req.Operation)
	result, err := s.srv.AppendOp(op)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return operationToProto(result), nil
}

func (s *Server) GetOperation(_ context.Context, req *pb.GetOperationRequest) (*pb.Operation, error) {
	op, err := s.srv.OpLog.Get(req.Seq)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return operationToProto(op), nil
}

func (s *Server) ListOperations(_ context.Context, req *pb.ListOperationsRequest) (*pb.ListOperationsResponse, error) {
	var ops []*types.Operation
	var err error

	switch {
	case req.ChangeId != "":
		version := req.Version
		if version == 0 {
			version = 1
		}
		ops, err = s.srv.OpLog.GetByChange(req.ChangeId, version)
	case req.Path != "":
		ops, err = s.srv.OpLog.GetByPath(req.Path)
	case req.Since > 0:
		ops, err = s.srv.OpLog.GetSince(req.Since)
	default:
		head, herr := s.srv.Head()
		if herr != nil {
			return nil, status.Errorf(codes.Internal, "%v", herr)
		}
		if head == 0 {
			return &pb.ListOperationsResponse{}, nil
		}
		ops, err = s.srv.OpLog.GetRange(1, head)
	}

	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}

	pbOps := make([]*pb.Operation, len(ops))
	for i, op := range ops {
		pbOps[i] = operationToProto(op)
	}
	return &pb.ListOperationsResponse{Operations: pbOps}, nil
}

func (s *Server) GetHead(_ context.Context, _ *pb.GetHeadRequest) (*pb.GetHeadResponse, error) {
	head, err := s.srv.Head()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return &pb.GetHeadResponse{Head: head}, nil
}

// --- Changes ---

func (s *Server) CreateChange(_ context.Context, req *pb.CreateChangeRequest) (*pb.Change, error) {
	ch, err := s.srv.CreateChange(req.Id, req.Title, req.Author, req.Target, req.Dependencies)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return changeToProto(ch), nil
}

func (s *Server) GetChange(_ context.Context, req *pb.GetChangeRequest) (*pb.Change, error) {
	ch, err := s.srv.GetChange(req.Id)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return changeToProto(ch), nil
}

func (s *Server) ListChanges(_ context.Context, req *pb.ListChangesRequest) (*pb.ListChangesResponse, error) {
	var statusFilter *types.ChangeStatus
	if req.Status != "" {
		s := types.ChangeStatus(req.Status)
		statusFilter = &s
	}
	changes, err := s.srv.ListChanges(statusFilter)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	pbChanges := make([]*pb.Change, len(changes))
	for i, ch := range changes {
		pbChanges[i] = changeToProto(ch)
	}
	return &pb.ListChangesResponse{Changes: pbChanges}, nil
}

func (s *Server) UpdateChangeStatus(_ context.Context, req *pb.UpdateChangeStatusRequest) (*pb.Change, error) {
	goStatus := protoChangeStatusToGo(req.Status)
	if err := s.srv.UpdateChangeStatus(req.Id, goStatus); err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	ch, err := s.srv.GetChange(req.Id)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return changeToProto(ch), nil
}

func (s *Server) UpdateChangeMetadata(_ context.Context, req *pb.UpdateChangeMetadataRequest) (*pb.Change, error) {
	var meta map[string]any
	if req.Metadata != nil {
		meta = req.Metadata.AsMap()
	}
	if err := s.srv.Changes.UpdateMetadata(req.Id, meta); err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	ch, err := s.srv.GetChange(req.Id)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return changeToProto(ch), nil
}

func (s *Server) AddVersion(_ context.Context, req *pb.AddVersionRequest) (*pb.Version, error) {
	v, err := s.srv.AddVersion(req.ChangeId, req.BaseSeq, req.Message, req.Operations)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return versionToProto(v), nil
}

// --- Views ---

func (s *Server) CreateView(_ context.Context, req *pb.CreateViewRequest) (*pb.View, error) {
	if req.View == nil {
		return nil, status.Error(codes.InvalidArgument, "view is required")
	}
	v := protoToView(req.View)
	if err := s.srv.CreateView(v); err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return viewToProto(v), nil
}

func (s *Server) GetView(_ context.Context, req *pb.GetViewRequest) (*pb.View, error) {
	v, err := s.srv.GetView(req.Id)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return viewToProto(v), nil
}

func (s *Server) ListViews(_ context.Context, req *pb.ListViewsRequest) (*pb.ListViewsResponse, error) {
	views, err := s.srv.Views.ListViews(req.Owner)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	pbViews := make([]*pb.View, len(views))
	for i, v := range views {
		pbViews[i] = viewToProto(v)
	}
	return &pb.ListViewsResponse{Views: pbViews}, nil
}

func (s *Server) DeleteView(_ context.Context, req *pb.DeleteViewRequest) (*pb.DeleteViewResponse, error) {
	if err := s.srv.Views.DeleteView(req.Id); err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return &pb.DeleteViewResponse{}, nil
}

func (s *Server) MaterializeView(_ context.Context, req *pb.MaterializeViewRequest) (*pb.FileTree, error) {
	ft, err := s.srv.MaterializeView(req.Id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return fileTreeToProto(ft), nil
}

func (s *Server) ReadFile(_ context.Context, req *pb.ReadFileRequest) (*pb.ReadFileResponse, error) {
	content, err := s.srv.ReadFile(req.ViewId, req.Path)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.ReadFileResponse{Content: content}, nil
}

// --- Workspaces ---

func (s *Server) CreateWorkspace(_ context.Context, req *pb.CreateWorkspaceRequest) (*pb.WorkspaceStatus, error) {
	ws, err := s.srv.CreateWorkspace(req.Id, req.ChangeId, req.AgentId, req.Dir)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return workspaceStatusToProto(ws.Status()), nil
}

func (s *Server) ListWorkspaces(_ context.Context, _ *pb.ListWorkspacesRequest) (*pb.ListWorkspacesResponse, error) {
	workspaces := s.srv.ListWorkspaces()
	pbWorkspaces := make([]*pb.WorkspaceStatus, len(workspaces))
	for i, ws := range workspaces {
		pbWorkspaces[i] = workspaceStatusToProto(ws.Status())
	}
	return &pb.ListWorkspacesResponse{Workspaces: pbWorkspaces}, nil
}

func (s *Server) GetWorkspace(_ context.Context, req *pb.GetWorkspaceRequest) (*pb.WorkspaceStatus, error) {
	ws, ok := s.srv.GetWorkspace(req.Id)
	if !ok {
		return nil, status.Errorf(codes.NotFound, "workspace not found: %s", req.Id)
	}
	return workspaceStatusToProto(ws.Status()), nil
}

func (s *Server) DestroyWorkspace(_ context.Context, req *pb.DestroyWorkspaceRequest) (*pb.DestroyWorkspaceResponse, error) {
	if err := s.srv.DestroyWorkspace(req.Id); err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.DestroyWorkspaceResponse{}, nil
}

func (s *Server) SyncWorkspace(_ context.Context, req *pb.SyncWorkspaceRequest) (*pb.WorkspaceStatus, error) {
	ws, ok := s.srv.GetWorkspace(req.Id)
	if !ok {
		return nil, status.Errorf(codes.NotFound, "workspace not found: %s", req.Id)
	}
	if err := ws.Sync(); err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return workspaceStatusToProto(ws.Status()), nil
}

func (s *Server) ScanWorkspace(_ context.Context, req *pb.ScanWorkspaceRequest) (*pb.ScanWorkspaceResponse, error) {
	ws, ok := s.srv.GetWorkspace(req.Id)
	if !ok {
		return nil, status.Errorf(codes.NotFound, "workspace not found: %s", req.Id)
	}
	ops, err := ws.ScanAndCapture()
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	pbOps := make([]*pb.Operation, len(ops))
	for i, op := range ops {
		pbOps[i] = operationToProto(op)
	}
	return &pb.ScanWorkspaceResponse{Operations: pbOps}, nil
}

// --- Queue ---

func (s *Server) Submit(_ context.Context, req *pb.SubmitRequest) (*pb.QueueEntry, error) {
	entry, err := s.srv.Submit(req.ChangeId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return queueEntryToProto(entry), nil
}

func (s *Server) GetQueueStatus(_ context.Context, _ *pb.GetQueueStatusRequest) (*pb.GetQueueStatusResponse, error) {
	entries := s.srv.GetQueueStatus()
	pbEntries := make([]*pb.QueueEntry, len(entries))
	for i, e := range entries {
		pbEntries[i] = queueEntryToProto(e)
	}
	return &pb.GetQueueStatusResponse{Entries: pbEntries}, nil
}

// --- Blobs ---

func (s *Server) PutBlob(_ context.Context, req *pb.PutBlobRequest) (*pb.PutBlobResponse, error) {
	hash, err := s.srv.Blobs.Put(req.Content)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	return &pb.PutBlobResponse{Hash: hash}, nil
}

func (s *Server) GetBlob(_ context.Context, req *pb.GetBlobRequest) (*pb.GetBlobResponse, error) {
	data, err := s.srv.Blobs.Get(req.Hash)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	return &pb.GetBlobResponse{Content: data}, nil
}

// --- Rebase ---

func (s *Server) RebaseChange(_ context.Context, req *pb.RebaseChangeRequest) (*pb.RebaseChangeResponse, error) {
	result, err := s.srv.RebaseChange(req.ChangeId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	pbConflicts := make([]*pb.RebaseConflict, len(result.Conflicts))
	for i, c := range result.Conflicts {
		var opSeq uint64
		if c.ConflictingOp != nil {
			opSeq = c.ConflictingOp.ID
		}
		pbConflicts[i] = &pb.RebaseConflict{
			Path:              c.Path,
			ChangeId:          c.ChangeID,
			ConflictingOpSeq:  opSeq,
			Message:           c.Message,
		}
	}
	return &pb.RebaseChangeResponse{
		OriginalCount: int32(len(result.OriginalOps)),
		RebasedCount:  int32(len(result.RebasedOps)),
		Conflicts:     pbConflicts,
	}, nil
}

func (s *Server) CheckConflicts(_ context.Context, req *pb.CheckConflictsRequest) (*pb.CheckConflictsResponse, error) {
	conflicts, err := s.srv.CheckConflicts(req.ChangeId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	pbConflicts := make([]*pb.RebaseConflict, len(conflicts))
	for i, c := range conflicts {
		var opSeq uint64
		if c.ConflictingOp != nil {
			opSeq = c.ConflictingOp.ID
		}
		pbConflicts[i] = &pb.RebaseConflict{
			Path:              c.Path,
			ChangeId:          c.ChangeID,
			ConflictingOpSeq:  opSeq,
			Message:           c.Message,
		}
	}
	return &pb.CheckConflictsResponse{
		ChangeId:  req.ChangeId,
		Conflicts: pbConflicts,
		Count:     int32(len(conflicts)),
	}, nil
}

// --- Events ---

func (s *Server) StreamEvents(req *pb.StreamEventsRequest, stream grpc.ServerStreamingServer[pb.Event]) error {
	var filterTypes []types.EventType
	for _, t := range req.Types {
		filterTypes = append(filterTypes, protoEventTypeToGo(t))
	}

	ch, cancel := s.srv.Events.Channel(filterTypes, 100)
	defer cancel()

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case event := <-ch:
			pbEvent, err := eventToProto(&event)
			if err != nil {
				continue
			}
			if err := stream.Send(pbEvent); err != nil {
				return err
			}
		}
	}
}

// --- Type Conversion: Proto → Go ---

func protoToOperation(p *pb.Operation) *types.Operation {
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

func protoToView(p *pb.View) *types.View {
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

// --- Type Conversion: Go → Proto ---

func operationToProto(op *types.Operation) *pb.Operation {
	p := &pb.Operation{
		Id:          op.ID,
		Timestamp:   timestamppb.New(op.Timestamp),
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
	if op.Metadata != nil {
		p.Metadata, _ = structpb.NewStruct(op.Metadata)
	}
	return p
}

func changeToProto(ch *types.Change) *pb.Change {
	p := &pb.Change{
		Id:             ch.ID,
		Title:          ch.Title,
		Author:         ch.Author,
		Target:         ch.Target,
		Status:         goChangeStatusToProto(ch.Status),
		CurrentVersion: ch.CurrentVersion,
		Dependencies:   ch.Dependencies,
		CreatedAt:      timestamppb.New(ch.CreatedAt),
		UpdatedAt:      timestamppb.New(ch.UpdatedAt),
	}
	for _, v := range ch.Versions {
		p.Versions = append(p.Versions, versionToProto(&v))
	}
	if ch.Metadata != nil {
		p.Metadata, _ = structpb.NewStruct(ch.Metadata)
	}
	return p
}

func versionToProto(v *types.Version) *pb.Version {
	p := &pb.Version{
		Number:     v.Number,
		Operations: v.Operations,
		BaseSeq:    v.BaseSeq,
		CreatedAt:  timestamppb.New(v.CreatedAt),
		Message:    v.Message,
	}
	if v.TestResult != nil {
		p.TestResult = &pb.TestResult{
			Status:  goTestStatusToProto(v.TestResult.Status),
			Output:  v.TestResult.Output,
			StartAt: timestamppb.New(v.TestResult.StartAt),
			EndAt:   timestamppb.New(v.TestResult.EndAt),
		}
	}
	return p
}

func viewToProto(v *types.View) *pb.View {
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

func fileTreeToProto(ft *types.FileTree) *pb.FileTree {
	p := &pb.FileTree{
		ViewId: ft.ViewID,
		Seq:    ft.Seq,
	}
	for _, e := range ft.Entries {
		entry := &pb.FileEntry{
			Path:        e.Path,
			ContentHash: e.ContentHash,
			IsConflict:  e.IsConflict,
		}
		if e.ConflictInfo != nil {
			entry.ConflictInfo = &pb.ConflictEvent{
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
		p.Entries = append(p.Entries, entry)
	}
	return p
}

func queueEntryToProto(e *types.QueueEntry) *pb.QueueEntry {
	return &pb.QueueEntry{
		ChangeId:   e.ChangeID,
		Version:    e.Version,
		EnteredAt:  timestamppb.New(e.EnteredAt),
		TestStatus: goTestStatusToProto(e.TestStatus),
		Position:   int32(e.Position),
	}
}

func workspaceStatusToProto(ws map[string]any) *pb.WorkspaceStatus {
	return &pb.WorkspaceStatus{
		Id:        strFromAny(ws["id"]),
		Dir:       strFromAny(ws["dir"]),
		ChangeId:  strFromAny(ws["change_id"]),
		ViewId:    strFromAny(ws["view_id"]),
		AgentId:   strFromAny(ws["agent_id"]),
		Version:   uint32FromAny(ws["version"]),
		FileCount: int32FromAny(ws["file_count"]),
		Watching:  boolFromAny(ws["watching"]),
		AutoSync:  boolFromAny(ws["auto_sync"]),
	}
}

func eventToProto(e *types.Event) (*pb.Event, error) {
	data, err := structpb.NewStruct(e.Data)
	if err != nil {
		return nil, err
	}
	return &pb.Event{
		Type:      goEventTypeToProto(e.Type),
		Timestamp: timestamppb.New(e.Timestamp),
		Data:      data,
	}, nil
}

// --- Enum Conversion: Go → Proto ---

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

func goTestStatusToProto(s types.TestStatus) pb.TestStatus {
	switch s {
	case types.TestStatusPending:
		return pb.TestStatus_TEST_STATUS_PENDING
	case types.TestStatusRunning:
		return pb.TestStatus_TEST_STATUS_RUNNING
	case types.TestStatusPassed:
		return pb.TestStatus_TEST_STATUS_PASSED
	case types.TestStatusFailed:
		return pb.TestStatus_TEST_STATUS_FAILED
	default:
		return pb.TestStatus_TEST_STATUS_UNSPECIFIED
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

// --- Helpers ---

func strFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func uint64FromAny(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case int:
		return uint64(n)
	case int64:
		return uint64(n)
	case float64:
		return uint64(n)
	default:
		return 0
	}
}

func int32FromAny(v any) int32 {
	switch n := v.(type) {
	case int:
		return int32(n)
	case int32:
		return n
	case int64:
		return int32(n)
	case float64:
		return int32(n)
	default:
		return 0
	}
}

func uint32FromAny(v any) uint32 {
	switch n := v.(type) {
	case uint32:
		return n
	case int:
		return uint32(n)
	case int64:
		return uint32(n)
	case float64:
		return uint32(n)
	default:
		return 0
	}
}

func boolFromAny(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}
