package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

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
		if a.attempt.Worktree.State != domain.WorktreeActive {
			return g, domain.Forbidden
		}
		if g.ResolvedRoot == project.RootPath {
			root, err := resolveExecutionRoot(r, project.NodeID, a.attempt.Worktree.Path)
			if err != nil || root.Path != a.attempt.Worktree.Path {
				return g, domain.PreconditionFailed
			}
			g.ResolvedRoot, g.ResourceKey = root.Path, root.ResourceKey
			write = true
		}
	}
	if write {
		claims, err := r.Claims(a.turn.ID)
		if err != nil {
			return g, err
		}
		for _, claim := range claims {
			if claim.NodeID == g.NodeID && claim.Key == g.ResourceKey && claim.AttemptID == a.attempt.ID {
				return g, nil
			}
		}
		return g, domain.Forbidden
	}
	return g, nil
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

func (s *Service) readArtifactVersion(ctx context.Context, id domain.ExecutionIdentity, in *domain.ToolVerifierReadArtifactInput,
	deferReceipt func(domain.ToolResponseReceipt), authorize func(domain.Reader) (domain.ArtifactVersion, error),
) (domain.ToolReadArtifactResult, error) {
	var out domain.ToolReadArtifactResult
	version, err := view(ctx, s, authorize)
	if err != nil {
		return out, err
	}
	var result domain.ToolReadArtifactResult
	if in == nil {
		var content domain.ArtifactContent
		content, err = s.blobs.ReadVersion(version)
		result.ArtifactContent = &content
	} else {
		result, err = s.readVerifierArtifactContent(ctx, version, *in)
	}
	if err != nil {
		return out, err
	}
	revalidate := func(r domain.Reader) error {
		current, err := authorize(r)
		if err != nil {
			return err
		}
		if current.ID != version.ID || current.ArtifactID != version.ArtifactID ||
			current.BlobHash != version.BlobHash || current.Size != version.Size {
			return domain.PreconditionFailed
		}
		return nil
	}
	actual := domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
	record := func(tx domain.Transaction, events *[]domain.Event) error {
		if result.Offset != nil && (*result.Offset != 0 || result.NextOffset != nil) {
			end := version.Size
			if result.NextOffset != nil {
				end = *result.NextOffset
			}
			return recordArtifactChunk(tx, events, id, actual, version, *result.Offset, end)
		}
		return auditTurnRead(tx, events, id, "artifact_read", actual)
	}
	if deferReceipt != nil {
		if err := s.read(ctx, revalidate); err != nil {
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
	return result, nil
}

func (s *Service) toolReadArtifact(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolReadArtifactInput, deferReceipt func(domain.ToolResponseReceipt)) (domain.ToolReadArtifactResult, error) {
	return s.readArtifactVersion(ctx, id, nil, deferReceipt, func(r domain.Reader) (domain.ArtifactVersion, error) {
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
			var err error
			allowed, err = delegationCanAccessArtifact(r, a, in.ArtifactRef, v)
			if err != nil {
				return domain.ArtifactVersion{}, err
			}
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
		if !in.HasSingleSource() || in.WritePath != "" || in.ExpectedHash != "" {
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
	data, err := s.artifactBytes(ctx, a, in.PublishInput)
	if err != nil {
		return out, err
	}
	blob, err := s.blobs.Put(bytes.NewReader(data))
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

func (s *Service) artifactBytes(ctx context.Context, a access, in domain.PublishInput) ([]byte, error) {
	if in.Content != nil {
		return []byte(*in.Content), nil
	}
	if a.attempt.Worktree == nil || a.attempt.Worktree.State != domain.WorktreeActive {
		return nil, domain.Forbidden
	}
	node, err := s.scopedExecutionNode(ctx, a.turn.ProjectID)
	if err != nil {
		return nil, err
	}
	directory, err := node.ResolveRoot(a.attempt.Worktree.Path)
	if err != nil || directory.Path != a.attempt.Worktree.Path {
		return nil, domain.PreconditionFailed
	}
	root, err := workspacefs.Open(directory.LocalPath, directory.Identity)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snapshot, exists, err := root.ObserveBytes(ctx, in.Path, s.blobs.MaxBytes())
	if err == nil && !exists {
		return nil, domain.NotFound
	}
	return snapshot.Data, workspaceFileError(err)
}
