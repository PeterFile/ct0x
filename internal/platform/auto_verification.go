package platform

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

var errAutomaticVerificationWaiting = errors.New("自动验证尚未就绪")

func validateAutomaticVerifier(r domain.Reader, scope domain.Scope, p domain.Policy) error {
	member, err := r.Member(scope, p.AutoVerifierMemberID)
	if err != nil {
		return err
	}
	if member.Status != domain.MemberActive || member.TaskID != "" ||
		(member.ThreadID != "" && member.ThreadID != scope.ThreadID) || !policyWorkerAllowed(p, member.ID) {
		return domain.Problem{Code: domain.Forbidden, Message: "请选择此策略范围内允许执行的在岗验证成员"}
	}
	return nil
}

func queueAutomaticVerification(tx domain.Transaction, task domain.Task, sub domain.Submission) error {
	scope, err := submissionVerificationScope(tx, task, sub)
	if errors.Is(err, domain.NotFound) || errors.Is(err, domain.PreconditionFailed) {
		return nil
	}
	if err != nil {
		return err
	}
	p, err := policy(tx, scope)
	if err != nil || !p.Enabled || p.AutoVerifierMemberID == "" {
		return err
	}
	project, err := tx.Project(scope.ProjectID)
	if err != nil {
		return err
	}
	return tx.EnqueueAutomaticVerification(domain.AutomaticVerification{Scope: scope, NodeID: project.NodeID, TaskID: task.ID, PolicyID: p.ID,
		PolicyRevision: p.Revision, VerificationRequestInput: domain.VerificationRequestInput{
			SubmissionID: sub.ID, VerifierMemberID: p.AutoVerifierMemberID}})
}

func checkAutomaticVerification(r domain.Reader, job domain.AutomaticVerification) error {
	project, err := r.Project(job.ProjectID)
	if err != nil {
		return err
	}
	if project.NodeID != job.NodeID {
		return domain.PreconditionFailed
	}
	p, err := policy(r, job.Scope)
	if err != nil {
		return err
	}
	if !p.Enabled || p.ID != job.PolicyID || p.Revision != job.PolicyRevision || p.AutoVerifierMemberID != job.VerifierMemberID {
		return domain.PreconditionFailed
	}
	if err := validateAutomaticVerifier(r, job.Scope, p); err != nil {
		return err
	}
	task, err := r.Task(job.Scope, job.TaskID)
	if err != nil {
		return err
	}
	sub, err := verificationSubmission(r, job.Scope, task, job.SubmissionID)
	if err != nil {
		return err
	}
	attempt, err := r.Attempt(job.ProjectID, sub.AttemptID)
	if err != nil {
		return err
	}
	if scheduler.Active(attempt.State) {
		return errAutomaticVerificationWaiting
	}
	if attempt.State != domain.RunSucceeded || attempt.TurnID == "" {
		return domain.PreconditionFailed
	}
	turn, err := r.Turn(attempt.TurnID)
	if err != nil {
		return err
	}
	if turn.Scope != job.Scope || turn.State != domain.RunSucceeded || turn.Receipt == nil || turn.Receipt.State != domain.RunSucceeded {
		return domain.PreconditionFailed
	}
	seal, err := r.SubmissionSealSequence(job.Scope, job.SubmissionID)
	if err == nil && seal == 0 {
		return domain.PreconditionFailed
	}
	return err
}

func (s *Service) scheduleAutomaticVerification(ctx context.Context) {
	const batch = 8
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var after int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		jobs, err := view(ctx, s, func(r domain.Reader) ([]domain.AutomaticVerification, error) {
			return r.AutomaticVerificationQueue(after, batch)
		})
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("读取自动验证队列失败", "error", err)
			}
			continue
		}
		for _, job := range jobs {
			after = job.Sequence
			if err := s.runAutomaticVerification(ctx, job); err != nil && ctx.Err() == nil {
				slog.Warn("安排自动验证失败", "submission_id", job.SubmissionID, "error", err)
			}
		}
		if len(jobs) < batch {
			after = 0
		}
	}
}

func (s *Service) runAutomaticVerification(ctx context.Context, job domain.AutomaticVerification) error {
	key := hash(string(job.SubmissionID) + ":" + string(job.PolicyID) + ":" + strconv.FormatInt(job.PolicyRevision, 10) + ":" + string(job.VerifierMemberID))
	record := domain.IdempotencyRecord{Operation: "request_automatic_verification", ActorID: domain.Platform,
		ScopeID: scopeID(job.Scope), Key: key, PayloadSHA256: key}
	_, err := s.requestVerification(ctx, job.Scope, job.TaskID, job.VerificationRequestInput, record, &job)
	switch {
	case err == nil, errors.Is(err, errAutomaticVerificationWaiting), errors.Is(err, archivedScope), errors.Is(err, domain.Unavailable):
		return nil
	case errors.Is(err, domain.NotFound), errors.Is(err, domain.PreconditionFailed), errors.Is(err, domain.Forbidden):
		err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
			if err := requireActiveScope(tx, job.Scope); err != nil {
				return err
			}
			return tx.FinishAutomaticVerification(job)
		})
		if errors.Is(err, domain.NotFound) || errors.Is(err, archivedScope) {
			return nil
		}
	}
	return err
}
