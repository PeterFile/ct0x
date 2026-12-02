package platform

import (
	"context"
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) Submit(ctx context.Context, scope domain.Scope, id domain.ID, in domain.SubmissionInput, m domain.Mutation) (domain.Submission, error) {
	return mutate(ctx, s, "submit:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Submission, error) {
		return submit(tx, events, scope, id, in, domain.LocalUser)
	})
}

func submit(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.SubmissionInput, actor domain.ID) (domain.Submission, error) {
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
	if scope.ThreadID == "" {
		scope.ThreadID = t.ThreadID
	}
	out = domain.Submission{ID: newID(), SubmissionInput: in, TaskID: id, TaskRevision: t.Revision, SubmittedBy: actor, CreatedAt: now()}
	if err := tx.InsertSubmission(scope, out); err != nil {
		return out, err
	}
	t.Status, t.CurrentSubmissionID = domain.TaskSubmitted, out.ID
	if err := tx.SaveTask(t.Task); err != nil {
		return out, err
	}
	notice, err := recordMessage(tx, events, scope, domain.Platform, domain.SourcePlatform, "已提交供你验收："+in.Summary)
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
	emit(events, domain.EventTask, scope, id)
	emit(events, domain.EventDecision, scope, d.ID)
	return out, nil
}

func (s *Service) Verify(ctx context.Context, scope domain.Scope, id domain.ID, in domain.VerificationInput, m domain.Mutation) (domain.Verification, error) {
	return mutate(ctx, s, "verify:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Verification, error) {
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
	policyScope := scope
	policyScope.ThreadID = task.ThreadID
	var currentPolicy *domain.Policy
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Verifications(scope, sub.TaskID, q)
		if err != nil {
			return false, err
		}
		for _, check := range page.Items {
			if check.SubmissionID != sub.ID || check.Outcome != domain.VerificationPassed ||
				(task.VerificationRequired && checkIndependentVerification(sub, check) != nil) {
				continue
			}
			if check.RequestID == "" {
				return true, nil
			}
			if currentPolicy == nil {
				p, err := policy(tx, policyScope)
				if err != nil {
					return false, err
				}
				currentPolicy = &p
			}
			if check.PolicyID != currentPolicy.ID {
				continue
			}
			if err := checkVerifierArtifactAuthors(tx, scope, sub.Artifacts, check.VerifierID); err != nil {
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
	return mutate(ctx, s, "review:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Review, error) {
		out, err := review(tx, events, scope, id, in)
		if err != nil {
			return out, err
		}
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := tx.PendingDecisions(scope, q)
			if err != nil {
				return out, err
			}
			for _, d := range page.Items {
				if d.TaskID != id || d.Question.Action != domain.ReviewSubmission || d.Question.SubmissionID != in.SubmissionID {
					continue
				}
				at := now()
				d.Status, d.WithdrawnAt = domain.DecisionWithdrawn, &at
				if err := tx.SaveDecision(d); err != nil {
					return out, err
				}
				emit(events, domain.EventDecision, d.Scope, d.ID)
			}
			if page.NextCursor == "" {
				break
			}
			q.Before = page.NextCursor
		}
		return out, nil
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
	if in.Repair && in.Outcome != domain.ReviewRejected {
		return out, domain.Invalid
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
	if in.Repair {
		if scope.ThreadID == "" {
			scope.ThreadID = t.ThreadID
		}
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
