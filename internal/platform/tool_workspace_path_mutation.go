package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const workspaceMovePending = "file_move_pending"
const workspaceMoveDisplaced = "file_move_displaced"

type workspaceMoveResult struct {
	Receipt domain.ToolRenameWorkspaceFileResult
	Error   domain.Code
}

func loadWorkspaceMove(prior *domain.IdempotencyRecord, out *workspaceMoveResult) error {
	if len(prior.Result) == 0 {
		return domain.PreconditionRequired
	}
	if err := json.Unmarshal(prior.Result, out); err != nil {
		return err
	}
	if out.Error != "" {
		return out.Error
	}
	return nil
}

func (s *Service) renameWorkspaceFile(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall,
	in domain.ToolRenameWorkspaceFileInput) (domain.ToolRenameWorkspaceFileResult, error) {
	var out workspaceMoveResult
	rec := memberIdempotency(id, call, in.IdempotencyKey)
	if !validIdempotency(rec) || in.Path == "" || in.Destination == "" || !validWorkspaceDigest(in.Revision) {
		return out.Receipt, domain.Invalid
	}
	rec.CreatedAt = now()
	release := s.guardFiles("turn:" + string(id.TurnID))
	defer release()

	var prior *domain.IdempotencyRecord
	authority, err := view(ctx, s, func(r domain.Reader) (workspaceWritePlan, error) {
		a, err := boundMemberAccess(r, id, call.Name)
		if err != nil {
			return workspaceWritePlan{}, err
		}
		if prior, err = r.Idempotency(rec); err != nil || prior != nil {
			return workspaceWritePlan{}, err
		}
		return planWorkspaceMutation(r, id, a, call.Name, in.WriteGrantID)
	})
	if err != nil {
		return out.Receipt, err
	}
	if prior != nil {
		err := loadWorkspaceMove(prior, &out)
		return out.Receipt, err
	}
	root, err := workspacefs.Open(authority.binding.root.LocalPath, authority.binding.root.Identity)
	if err != nil {
		return out.Receipt, workspaceFileError(err)
	}
	defer root.Close()
	limit := s.blobs.MaxBytes()
	prepared, err := root.PrepareFileMutation(ctx, workspacefs.FileMutationRequest{Source: in.Path,
		Destination: in.Destination, ExpectedRevision: in.Revision}, limit)
	if err != nil {
		return out.Receipt, workspaceFileError(err)
	}
	defer prepared.Close()
	plan := prepared.Plan()
	source, exists, err := root.ObserveBytes(ctx, in.Path, limit)
	if err != nil {
		return out.Receipt, workspaceFileError(err)
	}
	if !exists || source.Revision != in.Revision || source.SHA256 != plan.SourceBefore.SHA256 {
		return out.Receipt, domain.PreconditionFailed
	}
	preimage, err := s.blobs.Put(bytes.NewReader(source.Data))
	if err != nil {
		return out.Receipt, err
	}
	if preimage.Hash != plan.SourceBefore.SHA256 {
		return out.Receipt, domain.PreconditionFailed
	}
	planJSON, err := json.Marshal(plan)
	if err != nil {
		return out.Receipt, err
	}
	absent := domain.WorkspacePathState{Kind: "absent"}
	beforeState := createTreePathState(plan.SourceBefore)
	effects := []domain.WorkspaceOperationEffect{
		{Path: plan.SourceBefore.Path, Before: beforeState, After: absent},
		{Path: in.Destination, Before: absent, After: beforeState},
	}
	var op domain.WorkspaceOperation
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		a, err := boundMemberAccess(tx, id, call.Name)
		if err != nil {
			return err
		}
		prior, err := tx.ReserveIdempotency(rec)
		if err != nil {
			return err
		}
		if prior != nil {
			return loadWorkspaceMove(prior, &out)
		}
		current, err := planWorkspaceMutation(tx, id, a, call.Name, in.WriteGrantID)
		if err != nil {
			return err
		}
		if !authority.matches(current) {
			return domain.PreconditionFailed
		}
		op, err = tx.SaveOperation(domain.WorkspaceOperation{ID: newID(), ProjectID: id.ProjectID, ChannelID: id.ChannelID,
			TaskID: id.TaskID, TaskRevision: current.access.task.Revision, AssignmentID: id.AssignmentID, AttemptID: id.AttemptID,
			TurnID: id.TurnID, MemberID: id.MemberID, ResourceKey: current.binding.grant.ResourceKey,
			IdempotencyKey: string(id.TurnID) + ":" + string(call.Name) + ":" + in.IdempotencyKey, Path: in.Path, Kind: "rename",
			ExpectedHash: preimage.Hash, AfterHash: preimage.Hash, AfterSize: preimage.Size, PreimageExists: true, PreimageHash: preimage.Hash,
			PreimageSize: preimage.Size, CreatedAt: now(), Outcome: domain.OperationPending, ErrorCode: workspaceMovePending,
			Effects: effects, FileMovePlan: planJSON})
		if err == nil {
			emit(events, domain.EventOperation, id.Scope, op.ID)
		}
		return err
	})
	if err != nil || op.ID == "" {
		return out.Receipt, err
	}
	receipt, err := prepared.Publish(ctx)
	return s.saveWorkspaceMove(ctx, id, rec, op, in.Destination, receipt, err)
}

func (s *Service) saveWorkspaceMove(ctx context.Context, id domain.ExecutionIdentity, rec domain.IdempotencyRecord,
	op domain.WorkspaceOperation, destination string, receipt workspacefs.WriteReceipt,
	publishErr error) (domain.ToolRenameWorkspaceFileResult, error) {
	var out workspaceMoveResult
	switch {
	case publishErr == nil && receipt.Stage == workspacefs.StageDone && receipt.Effect == workspacefs.EffectApplied &&
		receipt.BeforeSHA256 == op.PreimageHash && receipt.AfterSHA256 == op.AfterHash:
		op.Outcome, op.ErrorCode = domain.OperationDone, ""
	case receipt.Effect == workspacefs.EffectApplied && receipt.BeforeSHA256 == op.PreimageHash && receipt.AfterSHA256 == op.AfterHash:
		op.Outcome, op.ErrorCode = domain.OperationSyncError, string(receipt.Stage)
	case receipt.Effect == workspacefs.EffectUnchanged:
		op.Outcome, op.ErrorCode = domain.OperationUnchanged, string(receipt.Stage)
	default:
		op.Outcome = domain.OperationUnknown
		if errors.Is(publishErr, workspacefs.ErrDisplacedPreimage) {
			op.ErrorCode = workspaceMoveDisplaced
		}
	}
	finished := now()
	op.FinishedAt = &finished
	if op.Outcome == domain.OperationDone || op.Outcome == domain.OperationSyncError {
		for i := range op.Effects {
			op.Effects[i].Observed = &op.Effects[i].After
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workspaceWriteReceiptTimeout)
	defer cancel()
	err := s.update(saveCtx, func(tx domain.Transaction, events *[]domain.Event) error {
		t, err := tx.Turn(id.TurnID)
		if err != nil {
			return err
		}
		if t.Scope != id.Scope || t.ClaimToken != id.ClaimToken {
			return domain.PreconditionFailed
		}
		if _, err := tx.SaveOperation(op); err != nil {
			return err
		}
		emit(events, domain.EventOperation, id.Scope, op.ID)
		switch op.Outcome {
		case domain.OperationDone:
			out.Receipt = domain.ToolRenameWorkspaceFileResult{OperationID: op.ID, Path: op.Path, Destination: destination,
				SHA256: op.PreimageHash, Size: op.PreimageSize}
		case domain.OperationUnchanged:
			out.Error = domain.PreconditionFailed
		default:
			out.Error = domain.PreconditionRequired
			return nil
		}
		rec.Result = auditPayload(out)
		return tx.CompleteIdempotency(rec)
	})
	if err == nil && out.Error != "" {
		err = out.Error
	}
	return out.Receipt, err
}
