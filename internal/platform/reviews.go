package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) Submit(ctx context.Context, scope domain.Scope, id domain.ID, in domain.SubmissionInput, m domain.Mutation) (domain.Submission, error) {
	var out domain.Submission
	record := domain.IdempotencyRecord{Operation: "submit:" + string(id), ActorID: domain.LocalUser,
		ScopeID: scopeID(scope), Key: m.Key, PayloadSHA256: m.PayloadSHA256}
	if !validIdempotency(record) {
		return out, domain.Invalid
	}
	prior, err := view(ctx, s, func(r domain.Reader) (*domain.IdempotencyRecord, error) { return r.Idempotency(record) })
	if err != nil {
		return out, err
	}
	if prior != nil {
		err = json.Unmarshal(prior.Result, &out)
		return out, err
	}
	seal, unlock, err := s.submissionWorktreeSeal(ctx, scope.ProjectID, id, in.AttemptID)
	if err != nil {
		return domain.Submission{}, err
	}
	defer unlock()
	return mutateScope(ctx, s, "submit:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Submission, error) {
		return submit(tx, events, scope, id, in, domain.LocalUser, seal)
	})
}

func submit(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.SubmissionInput, actor domain.ID, seal domain.WorktreeSeal) (domain.Submission, error) {
	var out domain.Submission
	t, err := tx.Task(scope, id)
	if err != nil {
		return out, err
	}
	if t.Status != domain.TaskOpen || t.Mandate == nil || t.Assignment == nil || t.ActiveAttemptID != in.AttemptID || strings.TrimSpace(in.Summary) == "" {
		return out, domain.Conflict
	}
	attempt, err := tx.Attempt(scope.ProjectID, in.AttemptID)
	if err != nil {
		return out, err
	}
	if attempt.TaskRevision != t.Revision || attempt.AssignmentID != t.Assignment.ID ||
		(actor != domain.LocalUser && t.Assignment.MemberID != actor) {
		return out, domain.PreconditionFailed
	}
	if attempt.Worktree != nil && (seal.Revision == "" || seal.BaseCommit != attempt.Worktree.BaseCommit) {
		return out, domain.Problem{Code: domain.PreconditionFailed, Message: "工作树版本尚未确认，请重新提交"}
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		inputs, err := tx.WorkInputs(scope, id, q)
		if err != nil {
			return out, err
		}
		for _, input := range inputs.Items {
			if input.AssignmentID == t.Assignment.ID && input.TaskRevision == t.Revision && input.Status == "pending" {
				return out, domain.Problem{Code: domain.PreconditionFailed, Message: "负责人须先确认已处理本次任务补充"}
			}
		}
		if inputs.NextCursor == "" {
			break
		}
		q.Before = inputs.NextCursor
	}
	if err := requireCurrentDependencies(tx, t); err != nil {
		return out, err
	}
	out = domain.Submission{ID: newID(), SubmissionInput: in, TaskID: id, TaskRevision: t.Revision, SubmittedBy: actor, CreatedAt: now()}
	var grantIDs []domain.ID
	if actor != domain.LocalUser {
		grantIDs, err = submissionArtifactGrantIDs(tx, scope, out)
		if err != nil {
			return domain.Submission{}, err
		}
	}
	if err := tx.InsertSubmission(scope, out); err != nil {
		return out, err
	}
	if attempt.Worktree != nil {
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: actor, Type: "submission_worktree",
			EntityType: "submission", EntityID: out.ID, Payload: auditPayload(seal), CreatedAt: out.CreatedAt}); err != nil {
			return out, err
		}
	}
	if err := attachNativeVerificationSubmission(tx, attempt, out); err != nil {
		return out, err
	}
	if len(grantIDs) != 0 {
		proof := struct {
			GrantIDs []domain.ID `json:"grant_ids"`
		}{GrantIDs: grantIDs}
		if err := tx.InsertAudit(domain.AuditEvent{ID: out.ID, Scope: scope, ActorID: actor,
			Type: domain.SubmissionArtifactGrantsEvent, EntityType: "submission", EntityID: out.ID,
			Payload: auditPayload(proof), CreatedAt: out.CreatedAt}); err != nil {
			return out, err
		}
	}
	t.Status, t.CurrentSubmissionID = domain.TaskSubmitted, out.ID
	if err := tx.SaveTask(t.Task); err != nil {
		return out, err
	}
	notice, err := recordTaskMessage(tx, events, scope, id, domain.Platform, domain.SourcePlatform, "已提交供你验收："+in.Summary)
	if err != nil {
		return out, err
	}
	p, err := policy(tx, scope)
	if err != nil {
		return out, err
	}
	d := domain.Decision{ID: newID(), Scope: scope, TaskID: id, TaskRevision: t.Revision, AssignmentID: t.Assignment.ID, MandateID: t.Mandate.ID,
		AuthorityGeneration: t.Mandate.AuthorityGeneration, OwnerMemberID: t.Assignment.MemberID, Kind: domain.GeneralDecision, Relay: "task_owner",
		Status: domain.DecisionOpen, SourceMessageID: notice.ID, AuthorMemberID: domain.Platform, Version: 1, CreatedAt: now(),
		Question: domain.DecisionQuestion{Text: "请验收此项交付", Facts: in.Summary, Action: domain.ReviewSubmission, PolicyRevision: p.Revision, SubmissionID: out.ID}}
	if err := tx.SaveDecision(d); err != nil {
		return out, err
	}
	if err := queueAutomaticVerification(tx, t.Task, out); err != nil {
		return out, err
	}
	emit(events, domain.EventTask, scope, id)
	emit(events, domain.EventDecision, scope, d.ID)
	return out, nil
}

func submissionArtifactGrantIDs(r domain.Reader, scope domain.Scope, sub domain.Submission) ([]domain.ID, error) {
	_, required, err := loadSubmissionArtifactVersions(r, scope, sub)
	if err != nil || len(required) == 0 {
		return nil, err
	}
	grants, err := r.ActiveSubmissionArtifactGrants(scope, sub.SubmittedBy, required)
	if err != nil {
		return nil, err
	}
	covered := make(map[domain.ArtifactRef]bool, len(required))
	grantIDs := make([]domain.ID, 0, len(grants))
	for _, grant := range grants {
		covered[grant.ArtifactRef] = true
		grantIDs = append(grantIDs, grant.ReadGrantID)
	}
	if len(covered) != len(required) {
		return nil, domain.Forbidden
	}
	return grantIDs, nil
}

func submissionArtifactVersions(r domain.Reader, scope domain.Scope, sub domain.Submission) (map[domain.ArtifactRef]domain.ArtifactVersion, error) {
	versions, required, err := loadSubmissionArtifactVersions(r, scope, sub)
	if err != nil || len(required) == 0 {
		return versions, err
	}
	granted, err := r.SealedSubmissionArtifactGrants(scope, sub.SubmittedBy, sub.ID, required)
	if err != nil {
		return nil, err
	}
	if len(granted) != len(required) {
		return nil, domain.Problem{Code: domain.Forbidden, Message: "无法确认当前提交仍有有效的原始成果读取授权。请拒收后确认授权并重新提交。"}
	}
	return versions, nil
}

func loadSubmissionArtifactVersions(r domain.Reader, scope domain.Scope, sub domain.Submission) (map[domain.ArtifactRef]domain.ArtifactVersion, []domain.ArtifactRef, error) {
	versions := make(map[domain.ArtifactRef]domain.ArtifactVersion, len(sub.Artifacts))
	var needsGrant []domain.ArtifactRef
	for _, ref := range sub.Artifacts {
		if _, ok := versions[ref]; ok {
			continue
		}
		v, err := r.ArtifactVersion(scope, ref)
		if err != nil {
			return nil, nil, err
		}
		if sub.SubmittedBy != domain.LocalUser && !memberCanReadArtifact(v, sub.SubmittedBy, sub.TaskID) {
			needsGrant = append(needsGrant, ref)
		}
		versions[ref] = v
	}
	return versions, needsGrant, nil
}

func (s *Service) Verify(ctx context.Context, scope domain.Scope, id domain.ID, in domain.VerificationInput, m domain.Mutation) (domain.Verification, error) {
	return mutateScope(ctx, s, "verify:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Verification, error) {
		sub, err := tx.Submission(scope, in.SubmissionID)
		if err != nil {
			return domain.Verification{}, err
		}
		if sub.TaskID != id {
			return domain.Verification{}, domain.NotFound
		}
		out := domain.Verification{ID: newID(), VerificationInput: in, TaskID: id, TaskRevision: sub.TaskRevision,
			Artifacts: sub.Artifacts, VerifierID: domain.LocalUser, CreatedAt: now()}
		task, err := tx.Task(scope, id)
		if err != nil {
			return domain.Verification{}, err
		}
		if task.VerificationRequired {
			if err := checkIndependentVerification(sub, out); err != nil {
				return domain.Verification{}, err
			}
		}
		emit(events, domain.EventTask, scope, id)
		return out, tx.InsertVerification(scope, out)
	})
}

func checkIndependentVerification(sub domain.Submission, check domain.Verification) error {
	if check.VerifierID == sub.SubmittedBy {
		return domain.Problem{Code: domain.Forbidden, Message: "独立验证需要由提交者之外的人完成"}
	}
	if check.Outcome != domain.VerificationPending && strings.TrimSpace(check.Evidence) == "" {
		return domain.Problem{Code: domain.Invalid, Message: "请填写对应提交版本的验证证据"}
	}
	return nil
}

func hasPassingVerification(tx domain.Reader, scope domain.Scope, sub domain.Submission, task domain.TaskDetails) (bool, error) {
	reportAuthors, err := tx.DeliveredWorkReportAuthors(scope, sub.TaskID, sub.TaskRevision)
	if err != nil {
		return false, err
	}
	var submittedScope domain.Scope
	var currentPolicy *domain.Policy
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Verifications(scope, sub.TaskID, q)
		if err != nil {
			return false, err
		}
		for _, check := range page.Items {
			if check.SubmissionID != sub.ID || check.Outcome != domain.VerificationPassed || slices.Contains(reportAuthors, check.VerifierID) ||
				(task.VerificationRequired && checkIndependentVerification(sub, check) != nil) {
				continue
			}
			if check.RequestID == "" {
				return true, nil
			}
			if currentPolicy == nil {
				submittedScope, err = submissionVerificationScope(tx, task.Task, sub)
				if err != nil {
					return false, err
				}
				p, err := policy(tx, submittedScope)
				if err != nil {
					return false, err
				}
				currentPolicy = &p
			}
			if check.PolicyID != currentPolicy.ID {
				continue
			}
			turn, err := tx.Turn(check.TurnID)
			if errors.Is(err, domain.NotFound) {
				continue
			}
			if err != nil {
				return false, err
			}
			if turn.Scope != submittedScope || turn.MemberID != check.VerifierID {
				continue
			}
			tree, err := nativeVerificationTreeForSubmission(tx, submittedScope, sub)
			if err != nil && !errors.Is(err, domain.PreconditionFailed) {
				return false, err
			}
			if err != nil {
				continue
			}
			if tree != nil {
				proven, err := nativeVerificationPassed(tx, turn, check, *tree)
				if err != nil {
					return false, err
				}
				if !proven {
					continue
				}
			}
			if len(sub.Artifacts) != 0 {
				if check.ArtifactReadSequence <= 0 {
					continue
				}
				seq, err := tx.SubmissionArtifactReadSequence(turn, sub.ID)
				if err != nil {
					return false, err
				}
				if seq != check.ArtifactReadSequence {
					continue
				}
			}
			if err := checkVerifierArtifactAuthors(tx, submittedScope, sub.Artifacts, check.VerifierID); err != nil {
				if errors.Is(err, domain.Forbidden) {
					continue
				}
				return false, err
			}
			return true, nil
		}
		if page.NextCursor == "" {
			return false, nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) Review(ctx context.Context, scope domain.Scope, id domain.ID, in domain.ReviewInput, m domain.Mutation) (domain.Review, error) {
	return mutateScope(ctx, s, "review:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Review, error) {
		return review(tx, events, scope, id, in)
	})
}

func review(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.ReviewInput) (domain.Review, error) {
	var out domain.Review
	t, err := tx.Task(scope, id)
	if err != nil {
		return out, err
	}
	if t.Status != domain.TaskSubmitted || t.CurrentSubmissionID != in.SubmissionID || t.Mandate == nil || t.Assignment == nil {
		return out, domain.PreconditionFailed
	}
	if in.Repair && in.Outcome != domain.ReviewRejected {
		return out, domain.Invalid
	}
	if in.Outcome == domain.ReviewAccepted || in.Repair {
		if err := requireCurrentDependencies(tx, t); err != nil {
			return out, err
		}
	}
	sub, err := tx.Submission(scope, in.SubmissionID)
	if err != nil {
		return out, err
	}
	if in.Outcome == domain.ReviewAccepted && t.VerificationRequired {
		passed, err := hasPassingVerification(tx, scope, sub, t)
		if err != nil {
			return out, err
		}
		if !passed {
			return out, domain.Problem{Code: domain.Conflict, Message: "请先完成当前提交版本的独立验证"}
		}
	}
	if in.Outcome == domain.ReviewAccepted {
		if err := reviewSubmittedWorktree(tx, scope.ProjectID, sub); err != nil {
			return out, err
		}
	}
	out = domain.Review{ID: newID(), ReviewInput: in, TaskID: id, TaskRevision: t.Revision, ReviewedBy: domain.LocalUser, CreatedAt: now()}
	if err := tx.InsertReview(scope, out); err != nil {
		return out, err
	}
	switch in.Outcome {
	case domain.ReviewAccepted:
		t.Status, t.ActiveAttemptID = domain.TaskAccepted, ""
		a := *t.Assignment
		a.Status, a.EndedAt = domain.AssignmentCompleted, &out.CreatedAt
		if err := tx.SaveAssignment(a); err != nil {
			return out, err
		}
	case domain.ReviewRejected:
		t.Status, t.ActiveAttemptID, t.CurrentSubmissionID = domain.TaskOpen, "", ""
	}
	if err := tx.SaveTask(t.Task); err != nil {
		return out, err
	}
	if t.Status == domain.TaskAccepted {
		if err := releaseTaskTeam(tx, events, scope, t.ID); err != nil {
			return out, err
		}
	}
	if in.Repair {
		p, err := policy(tx, scope)
		if err != nil {
			return out, err
		}
		req := t.TaskInput
		req.Title = "修复：" + req.Title
		req.Description = req.Description + "\n拒收原因：" + in.Reason
		child, err := createTaskWithDependencies(tx, events, scope, req, domain.LocalUser)
		if err != nil {
			return out, err
		}
		source, err := recordMessage(tx, events, scope, domain.LocalUser, domain.SourcePolicy, "请求修复："+in.Reason)
		if err != nil {
			return out, err
		}
		m, a, err := assign(tx, scope, child, t.Assignment.MemberID, p, source.ID, domain.RepairAuthority, 1, t.Mandate.GrantIDs)
		if err != nil {
			return out, err
		}
		out.RepairTaskID = child.ID
		rev := p.Revision
		if rev == 0 {
			rev = 1
		}
		if err := tx.InsertLineage(domain.TaskLineage{ID: newID(), Scope: scope, Kind: "repair", ChildTaskID: child.ID, ParentTaskID: id, ParentTaskRevision: t.Revision,
			ParentSubmissionID: sub.ID, ParentReviewID: out.ID, ParentMandateID: t.Mandate.ID, ChildMandateID: m.ID,
			PolicyRevision: rev, ArtifactVersions: sub.Artifacts, CreatedAt: now()}); err != nil {
			return out, err
		}
		if err := seedTask(tx, events, scope, child, a, source); err != nil {
			return out, err
		}
	}
	emit(events, domain.EventTask, scope, id)
	return out, nil
}

func reviewSubmittedWorktree(r domain.Reader, projectID domain.ID, submission domain.Submission) error {
	a, err := r.Attempt(projectID, submission.AttemptID)
	if err != nil || a.Worktree == nil {
		return err
	}
	if a.State != domain.RunSucceeded {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "请等工作树执行成功后再验收提交"}
	}
	executed, err := r.WorktreeRevision(projectID, a.ID)
	if err != nil {
		return err
	}
	submitted, err := r.SubmissionWorktreeRevision(projectID, submission.ID)
	if err != nil {
		return err
	}
	if executed == "" || submitted != executed {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "提交版本与工作树终态不一致，请退回后重新提交"}
	}
	return nil
}
