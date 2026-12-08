package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const (
	workspaceExchangePending        = "exchange_pending"
	workspaceExchangedWrongPreimage = "exchange_displaced_preimage"
	workspaceWriteReceiptTimeout    = 30 * time.Second
)

func exchangePreimageUnverified(code string) bool {
	return code == workspaceExchangePending || code == workspaceExchangedWrongPreimage
}

type workspaceWriteInput struct {
	grantID     domain.ID
	path        string
	expected    string
	revision    string
	offset      int64
	deleteBytes int64
	data        []byte
	artifact    *domain.PublishInput
	invalid     bool
}

type workspaceWriteResult struct {
	Version domain.ArtifactVersion
	File    *domain.ToolEditWorkspaceFileResult `json:",omitempty"`
	Error   domain.Code
}

type workspaceBinding struct {
	grant domain.WorkspaceGrant
	root  NodeRoot
}

func bindWorkspace(r domain.Reader, a access, grantID domain.ID, write bool) (workspaceBinding, error) {
	if a.delegation != nil {
		if !write || a.delegation.DirectoryWrite == nil || grantID != a.delegation.ID || a.attempt.ID == "" {
			return workspaceBinding{}, domain.Forbidden
		}
		node, root, err := activeDelegationDirectory(r, a.task, *a.delegation)
		if err != nil {
			return workspaceBinding{}, err
		}
		claims, err := r.Claims(a.turn.ID)
		if err != nil {
			return workspaceBinding{}, err
		}
		claimed := false
		for _, claim := range claims {
			if claim.NodeID == node && claim.Key == root.ResourceKey && claim.AttemptID == a.attempt.ID {
				claimed = true
				break
			}
		}
		if !claimed {
			return workspaceBinding{}, domain.Forbidden
		}
		roots, err := r.TurnExecutionRoots(a.turn.ID)
		if err != nil {
			return workspaceBinding{}, err
		}
		rooted := false
		for _, er := range roots {
			if er.NodeID == node && er.ResourceKey == root.ResourceKey && er.DelegationID == a.delegation.ID &&
				er.ResolvedRoot == root.Path && er.AttemptID == a.attempt.ID {
				rooted = true
				break
			}
		}
		if !rooted {
			return workspaceBinding{}, domain.Forbidden
		}
		grant := domain.WorkspaceGrant{
			ID:           a.delegation.ID,
			ProjectID:    a.turn.ProjectID,
			ChannelID:    a.turn.ChannelID,
			GrantInput:   domain.GrantInput{MemberID: a.member.ID, Scope: domain.ReadWrite},
			ResolvedRoot: root.Path,
			ResourceKey:  root.ResourceKey,
			NodeID:       node,
			Status:       domain.GrantActive,
		}
		return workspaceBinding{grant: grant, root: root}, nil
	}
	grant, err := authorizedGrant(r, a, grantID, write)
	if err != nil {
		return workspaceBinding{}, err
	}
	root, err := checkedGrantRoot(r, grant)
	return workspaceBinding{grant: grant, root: root}, err
}

func (b workspaceBinding) matches(current workspaceBinding) bool {
	return b.grant.ID == current.grant.ID && b.grant.NodeID == current.grant.NodeID &&
		b.root.Path == current.root.Path && b.root.ResourceKey == current.root.ResourceKey &&
		b.root.LocalPath == current.root.LocalPath && os.SameFile(b.root.Identity, current.root.Identity)
}

func workspaceFileError(err error) error {
	switch {
	case errors.Is(err, workspacefs.ErrConflict), errors.Is(err, workspacefs.ErrRootChanged), errors.Is(err, fs.ErrExist):
		return domain.Conflict
	case errors.Is(err, syscall.EXDEV):
		return domain.Problem{Code: domain.PreconditionFailed, Message: "目标文件与安全隔离容器不在同一文件系统，无法执行原子删除"}
	case errors.Is(err, workspacefs.ErrPath), errors.Is(err, workspacefs.ErrRange), errors.Is(err, workspacefs.ErrHash), errors.Is(err, workspacefs.ErrTooLarge):
		return domain.Invalid
	case errors.Is(err, workspacefs.ErrNotDirectory), errors.Is(err, workspacefs.ErrNotRegular), errors.Is(err, fs.ErrPermission):
		return domain.Forbidden
	case errors.Is(err, fs.ErrNotExist):
		return domain.NotFound
	default:
		return err
	}
}

func validWorkspaceDigest(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value
}

func (s *Service) toolEditWorkspaceFile(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, in domain.ToolEditWorkspaceFileInput) (domain.ToolEditWorkspaceFileResult, error) {
	var out domain.ToolEditWorkspaceFileResult
	invalid := in.Path == "" || in.Offset < 0 || in.DeleteBytes < 0 ||
		(in.ExpectedHash != "" && !validWorkspaceDigest(in.ExpectedHash)) ||
		(in.Revision != "" && !validWorkspaceDigest(in.Revision)) ||
		(in.ExpectedHash == "" && in.Revision == "" && (in.Offset != 0 || in.DeleteBytes != 0))
	data, err := base64.StdEncoding.Strict().DecodeString(in.Base64)
	result, err := s.writeWorkspace(ctx, id, call, in.IdempotencyKey, workspaceWriteInput{
		grantID: in.WriteGrantID, path: in.Path, expected: in.ExpectedHash, revision: in.Revision,
		offset: in.Offset, deleteBytes: in.DeleteBytes, data: data, invalid: invalid || err != nil,
	})
	if result.File != nil {
		out = *result.File
	}
	return out, err
}

func (s *Service) writeArtifact(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, in domain.ToolPublishInput) (domain.ArtifactVersion, error) {
	invalid := !in.HasSingleSource() || in.WritePath == "" || (in.ExpectedHash != "" && !validWorkspaceDigest(in.ExpectedHash))
	result, err := s.writeWorkspace(ctx, id, call, in.IdempotencyKey, workspaceWriteInput{
		grantID: in.WriteGrantID, path: in.WritePath, expected: in.ExpectedHash, artifact: &in.PublishInput, invalid: invalid,
	})
	return result.Version, err
}

type workspaceWritePlan struct {
	access  access
	binding workspaceBinding
}

func planWorkspaceMutation(r domain.Reader, id domain.ExecutionIdentity, a access, tool domain.ToolName, grantID domain.ID) (workspaceWritePlan, error) {
	if err := requireActiveScope(r, id.Scope); err != nil {
		return workspaceWritePlan{}, err
	}
	a, err := currentMemberAccess(r, a, tool, true)
	if err != nil {
		return workspaceWritePlan{}, err
	}
	root, err := bindWorkspace(r, a, grantID, true)
	return workspaceWritePlan{access: a, binding: root}, err
}

func (p workspaceWritePlan) matches(current workspaceWritePlan) bool {
	return p.binding.matches(current.binding) && p.access.task.Revision == current.access.task.Revision &&
		p.access.task.Mandate.ID == current.access.task.Mandate.ID
}

func (s *Service) writeWorkspace(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, idempotencyKey string, in workspaceWriteInput) (workspaceWriteResult, error) {
	var out workspaceWriteResult
	rec := memberIdempotency(id, call, idempotencyKey)
	if !validIdempotency(rec) {
		return out, domain.Invalid
	}
	rec.CreatedAt = now()
	release := s.guardFiles("turn:" + string(id.TurnID))
	defer release()

	var prior *domain.IdempotencyRecord
	plan, err := view(ctx, s, func(r domain.Reader) (workspaceWritePlan, error) {
		a, err := boundMemberAccess(r, id, call.Name)
		if err != nil {
			return workspaceWritePlan{}, err
		}
		if prior, err = r.Idempotency(rec); err != nil || prior != nil {
			return workspaceWritePlan{}, err
		}
		if in.invalid {
			return workspaceWritePlan{}, domain.Invalid
		}
		return planWorkspaceMutation(r, id, a, call.Name, in.grantID)
	})
	if err != nil {
		return out, err
	}
	if prior != nil {
		err := loadWorkspaceWriteResult(prior, &out)
		return out, err
	}

	root, err := workspacefs.Open(plan.binding.root.LocalPath, plan.binding.root.Identity)
	if err != nil {
		return out, workspaceFileError(err)
	}
	defer root.Close()
	limit := s.blobs.MaxBytes()
	replace := in.expected != "" || in.revision != ""
	before, exists, err := root.ObserveBytes(ctx, in.path, limit)
	if err != nil && (replace || !errors.Is(err, fs.ErrNotExist)) {
		return out, workspaceFileError(err)
	}
	matches := exists == replace && (in.expected == "" || before.SHA256 == in.expected) &&
		(in.revision == "" || before.Revision == in.revision)
	if in.artifact == nil && !matches {
		return out, domain.PreconditionFailed
	}
	data, blob, err := s.prepareWorkspaceWrite(ctx, plan.access, before, in, limit)
	if err != nil {
		return out, err
	}
	if matches && replace {
		preimage, err := s.blobs.Put(bytes.NewReader(before.Data))
		if err != nil {
			return out, err
		}
		if preimage.Hash != before.SHA256 {
			return out, domain.PreconditionFailed
		}
	}
	var creation *workspacefs.PreparedCreateTree
	var effects []domain.WorkspaceOperationEffect
	if matches && !replace {
		creation, err = root.PrepareCreateTree(ctx, in.path, data, limit)
		if err != nil {
			return out, workspaceFileError(err)
		}
		defer creation.Close()
		for _, effect := range creation.Effects() {
			effects = append(effects, domain.WorkspaceOperationEffect{
				Path: effect.Path, Before: domain.WorkspacePathState{Kind: "absent"}, After: createTreePathState(effect),
			})
		}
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
			return loadWorkspaceWriteResult(prior, &out)
		}
		current, err := planWorkspaceMutation(tx, id, a, call.Name, in.grantID)
		if err != nil {
			return err
		}
		if !plan.matches(current) {
			return domain.PreconditionFailed
		}
		if in.artifact != nil {
			if in.artifact.SourceTaskID != "" && in.artifact.SourceTaskID != current.access.task.ID {
				return domain.Forbidden
			}
			in.artifact.SourceTaskID = current.access.task.ID
			if err := writableArtifact(tx, current.access, *in.artifact); err != nil {
				return err
			}
			if in.artifact.ArtifactID != "" {
				artifact, err := tx.Artifact(id.Scope, in.artifact.ArtifactID)
				if err != nil {
					return err
				}
				if artifact.CurrentVersionID != in.artifact.ExpectedVersionID {
					out.Version, err = publishArtifact(tx, events, id.Scope, *in.artifact, blob, id.MemberID, "")
					if err != nil {
						return err
					}
					rec.Result = auditPayload(out)
					return tx.CompleteIdempotency(rec)
				}
			}
		}

		if !matches {
			return domain.PreconditionFailed
		}
		kind, pendingCode := "create", ""
		if replace {
			kind, pendingCode = "replace", workspaceExchangePending
		}
		op, err = tx.SaveOperation(domain.WorkspaceOperation{ID: newID(), ProjectID: id.ProjectID, ChannelID: id.ChannelID, TaskID: id.TaskID,
			TaskRevision: current.access.task.Revision, AssignmentID: id.AssignmentID, AttemptID: id.AttemptID, TurnID: id.TurnID, MemberID: id.MemberID,
			ResourceKey: current.binding.root.ResourceKey, IdempotencyKey: string(id.TurnID) + ":" + string(call.Name) + ":" + idempotencyKey, Path: in.path, Kind: kind,
			ExpectedHash: before.SHA256, AfterHash: blob.Hash, AfterSize: blob.Size, PreimageExists: exists, PreimageHash: before.SHA256,
			PreimageSize: int64(len(before.Data)), Outcome: domain.OperationPending, ErrorCode: pendingCode, CreatedAt: now(), Effects: effects})
		if err == nil {
			emit(events, domain.EventOperation, id.Scope, op.ID)
		}
		if err == nil && creation != nil {
			err = tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: id.Scope, ActorID: id.MemberID,
				Type: "workspace_prepared_tree", EntityType: "turn", EntityID: id.TurnID,
				Payload: auditPayload(map[string]any{"operation_id": op.ID, "stage_path": creation.StagePath()}), CreatedAt: now()})
		}
		return err
	})
	if err != nil || op.ID == "" {
		return out, err
	}

	var receipt workspacefs.WriteReceipt
	if replace {
		receipt, err = root.WriteObservedBytes(ctx, op.Path, before, data, limit)
	} else {
		receipt, err = creation.Publish(ctx)
	}
	switch {
	case err == nil && receipt.Stage == workspacefs.StageDone && receipt.AfterSHA256 == op.AfterHash:
		op.Outcome, op.ObservedHash, op.ObservedSize = domain.OperationDone, op.AfterHash, op.AfterSize
	case receipt.Effect == workspacefs.EffectApplied && receipt.AfterSHA256 == op.AfterHash:
		op.Outcome, op.ObservedHash, op.ObservedSize = domain.OperationSyncError, op.AfterHash, op.AfterSize
	case receipt.Effect == workspacefs.EffectUnchanged:
		op.Outcome = domain.OperationUnchanged
	default:
		op.Outcome = domain.OperationUnknown
	}
	finished := now()
	op.FinishedAt = &finished
	op.ErrorCode = ""
	if errors.Is(err, workspacefs.ErrDisplacedPreimage) {
		op.ErrorCode = workspaceExchangedWrongPreimage
	} else if replace && op.Outcome == domain.OperationUnknown {
		op.ErrorCode = workspaceExchangePending
	} else if err != nil {
		op.ErrorCode = string(receipt.Stage)
	} else if op.Outcome == domain.OperationUnknown {
		op.ErrorCode = "write_effect_unverified"
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workspaceWriteReceiptTimeout)
	defer cancel()
	err = s.update(saveCtx, func(tx domain.Transaction, events *[]domain.Event) error {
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
		if receipt.RecoveryPath != "" {
			evidence := struct {
				OperationID  domain.ID `json:"operation_id"`
				RetainedPath string    `json:"retained_path"`
			}{op.ID, receipt.RecoveryPath}
			if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: id.Scope, ActorID: id.MemberID,
				Type: "workspace_retained_preimage", EntityType: "turn", EntityID: id.TurnID,
				Payload: auditPayload(evidence), CreatedAt: finished}); err != nil {
				return err
			}
		}
		switch op.Outcome {
		case domain.OperationDone:
			if in.artifact != nil {
				out.Version, err = publishArtifact(tx, events, id.Scope, *in.artifact, blob, id.MemberID, op.ID)
				if err != nil {
					return err
				}
			} else {
				out.File = &domain.ToolEditWorkspaceFileResult{OperationID: op.ID, Path: op.Path, SHA256: op.AfterHash, Size: op.AfterSize}
			}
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
	return out, err
}

func loadWorkspaceWriteResult(prior *domain.IdempotencyRecord, out *workspaceWriteResult) error {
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

func (s *Service) prepareWorkspaceWrite(ctx context.Context, a access, before workspacefs.ByteSnapshot, in workspaceWriteInput, limit int64) ([]byte, artifactfs.Blob, error) {
	if in.artifact != nil {
		data, err := s.artifactBytes(ctx, a, *in.artifact)
		if err != nil {
			return nil, artifactfs.Blob{}, err
		}
		blob, err := s.blobs.Put(bytes.NewReader(data))
		return data, blob, err
	}
	size := int64(len(before.Data))
	if in.offset > size || in.deleteBytes > size-in.offset || int64(len(in.data)) > limit-(size-in.deleteBytes) {
		return nil, artifactfs.Blob{}, domain.Invalid
	}
	data := make([]byte, 0, size-in.deleteBytes+int64(len(in.data)))
	data = append(data, before.Data[:in.offset]...)
	data = append(data, in.data...)
	data = append(data, before.Data[in.offset+in.deleteBytes:]...)
	digest := sha256.Sum256(data)
	return data, artifactfs.Blob{Hash: hex.EncodeToString(digest[:]), Size: int64(len(data))}, nil
}
