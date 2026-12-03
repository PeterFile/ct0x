package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

func authorizedGrant(r domain.Reader, a access, id domain.ID, write bool) (domain.WorkspaceGrant, error) {
	var g domain.WorkspaceGrant
	if id == "" || a.task.Mandate == nil || a.attempt.ID == "" || (write && !a.task.WorkspaceWrite) {
		return g, domain.Forbidden
	}
	allowed := false
	for _, grant := range a.task.Mandate.GrantIDs {
		if grant == id {
			allowed = true
			break
		}
	}
	if !allowed {
		return g, domain.Forbidden
	}
	var err error
	g, err = r.Grant(a.turn.Scope, id)
	if err != nil {
		return g, err
	}
	if !usableGrant(g, a.member.ID, write) {
		return g, domain.Forbidden
	}
	if a.attempt.Worktree != nil {
		project, err := r.Project(a.turn.ProjectID)
		if err != nil {
			return g, err
		}
		if a.attempt.Worktree.State != domain.WorktreeActive || g.ResolvedRoot != project.RootPath {
			if write {
				return g, domain.Forbidden
			}
			return g, nil
		}
		g.ResolvedRoot = a.attempt.Worktree.Path
		claims, err := r.Claims(a.turn.ID)
		if err != nil {
			return g, err
		}
		if len(claims) != 1 || claims[0].AttemptID != a.attempt.ID {
			return g, domain.Forbidden
		}
		g.ResourceKey = claims[0].Key
	} else if write {
		claims, err := r.Claims(a.turn.ID)
		if err != nil {
			return g, err
		}
		for _, claim := range claims {
			if claim.Key == g.ResourceKey && claim.AttemptID == a.attempt.ID {
				return g, nil
			}
		}
		return g, domain.Forbidden
	}
	return g, nil
}

func (s *Service) toolWorkspaceRead(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolReadArtifactInput) (domain.ToolReadArtifactResult, error) {
	var out domain.ToolReadArtifactResult
	release := s.guardFiles("turn:" + string(id.TurnID))
	defer release()
	g, err := view(ctx, s, func(r domain.Reader) (domain.WorkspaceGrant, error) {
		a, err := memberAccess(r, id, domain.ToolReadArtifact, false)
		if err != nil {
			return domain.WorkspaceGrant{}, err
		}
		return authorizedGrant(r, a, in.ReadGrantID, false)
	})
	if err != nil {
		return out, err
	}
	root, err := openGrant(g)
	if err != nil {
		return out, err
	}
	defer root.Close()
	snapshot, err := root.Read(ctx, in.Path)
	if err != nil {
		return out, err
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		a, err := memberAccess(tx, id, domain.ToolReadArtifact, false)
		if err != nil {
			return err
		}
		current, err := authorizedGrant(tx, a, in.ReadGrantID, false)
		if err != nil {
			return err
		}
		if current.ResourceKey != g.ResourceKey || current.ResolvedRoot != g.ResolvedRoot {
			return domain.PreconditionFailed
		}
		evidence := domain.WorkspaceRead{GrantID: g.ID, ResourceKey: g.ResourceKey, Path: in.Path, SHA256: snapshot.SHA256, Size: int64(len(snapshot.Text))}
		return auditTurnRead(tx, events, id, "workspace_read", evidence)
	})
	if err != nil {
		return out, err
	}
	return domain.ToolReadArtifactResult{Path: in.Path, Text: &snapshot.Text}, nil
}

func auditTurnRead(tx domain.Transaction, events *[]domain.Event, id domain.ExecutionIdentity, kind string, evidence any) error {
	event := domain.AuditEvent{ID: newID(), Scope: id.Scope, ActorID: id.MemberID, Type: kind, EntityType: "turn", EntityID: id.TurnID,
		Payload: auditPayload(evidence), CreatedAt: now()}
	if err := tx.InsertAudit(event); err != nil {
		return err
	}
	emit(events, domain.EventTurn, id.Scope, id.TurnID)
	return nil
}

func (s *Service) readArtifactVersion(ctx context.Context, id domain.ExecutionIdentity, deferReceipt func(domain.ToolResponseReceipt), authorize func(domain.Reader) (domain.ArtifactVersion, error)) (domain.ToolReadArtifactResult, error) {
	var out domain.ToolReadArtifactResult
	version, err := view(ctx, s, authorize)
	if err != nil {
		return out, err
	}
	content, err := s.blobs.ReadVersion(version)
	if err != nil {
		return out, err
	}
	revalidate := func(r domain.Reader) error {
		current, err := authorize(r)
		if err != nil {
			return err
		}
		if current.BlobHash != version.BlobHash || current.Size != version.Size {
			return domain.PreconditionFailed
		}
		return nil
	}
	actual := domain.ArtifactRef{ArtifactID: content.Version.ArtifactID, VersionID: content.Version.ID}
	record := func(tx domain.Transaction, events *[]domain.Event) error {
		return auditTurnRead(tx, events, id, "artifact_read", actual)
	}
	if deferReceipt != nil {
		if err := s.db.View(ctx, revalidate); err != nil {
			return out, err
		}
		deferReceipt(func(ctx context.Context) error { return s.update(ctx, record) })
	} else {
		err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			if err := revalidate(tx); err != nil {
				return err
			}
			return record(tx, events)
		})
		if err != nil {
			return out, err
		}
	}
	return domain.ToolReadArtifactResult{ArtifactContent: &content}, nil
}

func (s *Service) toolReadArtifact(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolReadArtifactInput, deferReceipt func(domain.ToolResponseReceipt)) (domain.ToolReadArtifactResult, error) {
	return s.readArtifactVersion(ctx, id, deferReceipt, func(r domain.Reader) (domain.ArtifactVersion, error) {
		a, err := memberAccess(r, id, domain.ToolReadArtifact, false)
		if err != nil {
			return domain.ArtifactVersion{}, err
		}
		if in.ArtifactID == "" || in.VersionID == "" {
			return domain.ArtifactVersion{}, domain.Invalid
		}
		if in.ReadGrantID != "" {
			if a.delegation != nil {
				return domain.ArtifactVersion{}, domain.Forbidden
			}
			return grantedArtifactVersion(r, a.turn.Scope, a.member.ID, in.ArtifactRef, in.ReadGrantID)
		}
		v, err := r.ArtifactVersion(a.turn.Scope, in.ArtifactRef)
		if err != nil {
			return domain.ArtifactVersion{}, err
		}
		allowed := memberCanReadArtifact(v, a.member.ID, a.task.ID)
		if a.delegation != nil {
			allowed = slices.Contains(a.delegation.Artifacts, in.ArtifactRef) || (v.AuthorID == a.member.ID && taskArtifact(a.task, v))
		}
		if !allowed {
			return domain.ArtifactVersion{}, domain.Forbidden
		}
		return v, nil
	})
}

func memberCanReadArtifact(v domain.ArtifactVersion, memberID, taskID domain.ID) bool {
	return v.AuthorID == memberID || (taskID != "" && v.SourceTaskID == taskID)
}

func (s *Service) toolPublish(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, in domain.ToolPublishInput) (domain.ArtifactVersion, error) {
	var out domain.ArtifactVersion
	request := memberIdempotency(id, call, in.IdempotencyKey)
	if !validIdempotency(request) {
		return out, domain.Invalid
	}
	if in.ArtifactID != "" {
		release := s.guardFiles("artifact:" + string(in.ArtifactID))
		defer release()
	}
	if in.WriteGrantID != "" {
		return s.writeArtifact(ctx, id, call, in)
	}
	var a access
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) {
		var err error
		a, err = boundMemberAccess(r, id, call.Name)
		if err != nil {
			return nil, err
		}
		if prior, err := r.Idempotency(request); err != nil || prior != nil {
			return prior, err
		}
		if (in.Content == nil) == (in.Path == "") || in.WritePath != "" || in.ExpectedHash != "" {
			return nil, domain.Invalid
		}
		a, err = currentMemberAccess(r, a, call.Name, true)
		return nil, err
	})
	if err != nil {
		return out, err
	}
	if prior != nil {
		if len(prior.Result) == 0 {
			return out, domain.PreconditionRequired
		}
		err = json.Unmarshal(prior.Result, &out)
		return out, err
	}
	text, err := artifactText(ctx, a, in.PublishInput)
	if err != nil {
		return out, err
	}
	blob, err := s.blobs.Put(strings.NewReader(text))
	if err != nil {
		return out, err
	}
	return memberMutation(ctx, s, id, call, in.IdempotencyKey, func(tx domain.Transaction, events *[]domain.Event, a access) (domain.ArtifactVersion, error) {
		if in.SourceTaskID != "" && in.SourceTaskID != a.task.ID {
			return out, domain.Forbidden
		}
		in.SourceTaskID = a.task.ID
		if err := writableArtifact(tx, a, in.PublishInput); err != nil {
			return out, err
		}
		return publishArtifact(tx, events, a.turn.Scope, in.PublishInput, blob, a.member.ID, "")
	})
}

func writableArtifact(r domain.Reader, a access, in domain.PublishInput) error {
	if in.ArtifactID == "" {
		if in.ExpectedVersionID != "" || strings.TrimSpace(in.Name) == "" {
			return domain.Invalid
		}
		return nil
	}
	if in.ExpectedVersionID == "" {
		return domain.PreconditionFailed
	}
	ref := domain.ArtifactRef{ArtifactID: in.ArtifactID, VersionID: in.ExpectedVersionID}
	v, err := r.ArtifactVersion(a.turn.Scope, ref)
	if err != nil {
		return err
	}
	authored := v.AuthorID == a.member.ID
	sameTask := taskArtifact(a.task, v)
	allowed := authored || sameTask
	if a.delegation != nil {
		allowed = authored && sameTask
	}
	if !allowed {
		return domain.Forbidden
	}
	return nil
}

func artifactText(ctx context.Context, a access, in domain.PublishInput) (string, error) {
	if in.Content != nil {
		return *in.Content, nil
	}
	if a.attempt.Worktree == nil || a.attempt.Worktree.State != domain.WorktreeActive {
		return "", domain.Forbidden
	}
	path, _, info, err := workspacefs.ResolveRoot(a.attempt.Worktree.Path)
	if err != nil || path != a.attempt.Worktree.Path {
		return "", domain.PreconditionFailed
	}
	root, err := workspacefs.Open(path, info)
	if err != nil {
		return "", err
	}
	defer root.Close()
	snapshot, err := root.Read(ctx, in.Path)
	return snapshot.Text, err
}

type publicationResult struct {
	Version domain.ArtifactVersion
	Error   domain.Code
}

type writePlan struct {
	access access
	grant  domain.WorkspaceGrant
}

func (s *Service) writeArtifact(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall, in domain.ToolPublishInput) (domain.ArtifactVersion, error) {
	var out publicationResult
	rec := memberIdempotency(id, call, in.IdempotencyKey)
	if !validIdempotency(rec) {
		return out.Version, domain.Invalid
	}
	rec.CreatedAt = now()
	release := s.guardFiles("turn:" + string(id.TurnID))
	defer release()
	var prior *domain.IdempotencyRecord
	plan, err := view(ctx, s, func(r domain.Reader) (writePlan, error) {
		var plan writePlan
		a, err := boundMemberAccess(r, id, call.Name)
		if err != nil {
			return plan, err
		}
		if prior, err = r.Idempotency(rec); err != nil || prior != nil {
			return plan, err
		}
		if (in.Content == nil) == (in.Path == "") || in.WritePath == "" ||
			(in.ExpectedHash != "" && len(in.ExpectedHash) != 64) {
			return plan, domain.Invalid
		}
		a, err = currentMemberAccess(r, a, call.Name, false)
		if err != nil {
			return plan, err
		}
		plan.access = a
		plan.grant, err = authorizedGrant(r, a, in.WriteGrantID, true)
		return plan, err
	})
	if err != nil {
		return out.Version, err
	}
	if prior != nil {
		if len(prior.Result) == 0 {
			return out.Version, domain.PreconditionRequired
		}
		if err := json.Unmarshal(prior.Result, &out); err != nil {
			return out.Version, err
		}
		if out.Error != "" {
			return out.Version, out.Error
		}
		return out.Version, nil
	}
	text, probeErr := artifactText(ctx, plan.access, in.PublishInput)
	var root *workspacefs.Root
	var blob artifactfs.Blob
	var before workspacefs.Snapshot
	var exists bool
	if probeErr == nil {
		blob, probeErr = s.blobs.Put(strings.NewReader(text))
	}
	if probeErr == nil {
		root, probeErr = openGrant(plan.grant)
	}
	if root != nil {
		defer root.Close()
		before, exists, probeErr = root.Observe(ctx, in.WritePath)
	}
	kind := "create"
	if in.ExpectedHash != "" {
		kind = "replace"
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
			if len(prior.Result) == 0 {
				return domain.PreconditionRequired
			}
			return json.Unmarshal(prior.Result, &out)
		}
		a, err = currentMemberAccess(tx, a, call.Name, true)
		if err != nil {
			return err
		}
		if in.SourceTaskID != "" && in.SourceTaskID != a.task.ID {
			return domain.Forbidden
		}
		in.SourceTaskID = a.task.ID
		if err := writableArtifact(tx, a, in.PublishInput); err != nil {
			return err
		}
		g, err := authorizedGrant(tx, a, in.WriteGrantID, true)
		if err != nil {
			return err
		}
		if g.ID != plan.grant.ID || g.ResourceKey != plan.grant.ResourceKey || g.ResolvedRoot != plan.grant.ResolvedRoot ||
			a.task.Revision != plan.access.task.Revision || a.task.Mandate.ID != plan.access.task.Mandate.ID {
			return domain.PreconditionFailed
		}
		if probeErr != nil {
			return probeErr
		}
		if in.ArtifactID != "" {
			artifact, err := tx.Artifact(id.Scope, in.ArtifactID)
			if err != nil {
				return err
			}
			if artifact.CurrentVersionID != in.ExpectedVersionID {
				out.Version, err = publishArtifact(tx, events, id.Scope, in.PublishInput, blob, a.member.ID, "")
				if err != nil {
					return err
				}
				rec.Result = auditPayload(out)
				return tx.CompleteIdempotency(rec)
			}
		}
		if (kind == "replace" && (!exists || before.SHA256 != in.ExpectedHash)) || (kind == "create" && exists) {
			return domain.PreconditionFailed
		}
		op = domain.WorkspaceOperation{ID: newID(), ProjectID: id.ProjectID, ChannelID: id.ChannelID, TaskID: id.TaskID,
			TaskRevision: a.task.Revision, AssignmentID: id.AssignmentID, AttemptID: id.AttemptID, TurnID: id.TurnID, MemberID: id.MemberID,
			ResourceKey: g.ResourceKey, IdempotencyKey: string(id.TurnID) + ":" + in.IdempotencyKey, Path: in.WritePath, Kind: kind,
			ExpectedHash: in.ExpectedHash, AfterHash: blob.Hash, AfterSize: blob.Size, PreimageExists: exists, PreimageHash: before.SHA256,
			PreimageSize: int64(len(before.Text)), Outcome: domain.OperationPending, CreatedAt: now()}
		op, err = tx.SaveOperation(op)
		emit(events, domain.EventOperation, id.Scope, op.ID)
		return err
	})
	if err != nil {
		return out.Version, err
	}
	if op.ID == "" {
		if out.Error != "" {
			return out.Version, out.Error
		}
		return out.Version, nil
	}

	var receipt workspacefs.WriteReceipt
	if op.Kind == "create" {
		receipt, err = root.Create(ctx, op.Path, text)
	} else {
		receipt, err = root.Replace(ctx, op.Path, op.ExpectedHash, text)
	}
	switch {
	case err == nil && receipt.Stage == workspacefs.StageDone:
		op.Outcome, op.ObservedHash, op.ObservedSize = domain.OperationDone, op.AfterHash, op.AfterSize
	case receipt.Effect == workspacefs.EffectApplied:
		op.Outcome, op.ObservedHash, op.ObservedSize = domain.OperationSyncError, op.AfterHash, op.AfterSize
	case receipt.Effect == workspacefs.EffectUnchanged:
		op.Outcome = domain.OperationUnchanged
	default:
		op.Outcome = domain.OperationUnknown
	}
	finished := now()
	op.FinishedAt = &finished
	if err != nil {
		op.ErrorCode = string(receipt.Stage)
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	saveErr := s.update(saveCtx, func(tx domain.Transaction, events *[]domain.Event) error {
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
			out.Version, err = publishArtifact(tx, events, id.Scope, in.PublishInput, blob, id.MemberID, op.ID)
			if err != nil {
				return err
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
	if saveErr != nil {
		return out.Version, saveErr
	}
	if out.Error != "" {
		return out.Version, out.Error
	}
	return out.Version, nil
}
