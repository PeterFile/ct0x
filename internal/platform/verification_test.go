package platform_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRequiredVerificationRejectsSelfReportAndEmptyEvidence(t *testing.T) {
	t.Run("local submitter", func(t *testing.T) {
		f, task, sub := submitForVerification(t, true, false)
		input := domain.VerificationInput{SubmissionID: sub.ID, Kind: "手工验证", Outcome: domain.VerificationPassed}
		if _, err := f.s.Verify(f.ctx, f.scope, task.ID, input, key("empty self check")); !errors.Is(err, domain.Forbidden) {
			t.Errorf("accepted local submitter's empty self-check: %v", err)
		}
		input.Evidence = "比对固定版本的正文与验收标记"
		if _, err := f.s.Verify(f.ctx, f.scope, task.ID, input, key("self check with evidence")); !errors.Is(err, domain.Forbidden) {
			t.Errorf("accepted local submitter's self-check with evidence: %v", err)
		}
		oldCheck := domain.Verification{ID: "old-self-check", VerificationInput: input, TaskID: task.ID, VerifierID: sub.SubmittedBy, CreatedAt: time.Now().UTC()}
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.InsertVerification(f.scope, oldCheck) }); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.Review(f.ctx, f.scope, task.ID, domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}, key("accept after self check")); !errors.Is(err, domain.Conflict) {
			t.Errorf("accepted without independent verification: %v", err)
		}
	})

	t.Run("member submitter", func(t *testing.T) {
		f, task, sub := submitForVerification(t, true, true)
		input := domain.VerificationInput{SubmissionID: sub.ID, Kind: "固定版本内容验证", Outcome: domain.VerificationPassed, Evidence: " \t\n "}
		if _, err := f.s.Verify(f.ctx, f.scope, task.ID, input, key("empty independent check")); !errors.Is(err, domain.Invalid) {
			t.Errorf("accepted empty independent evidence: %v", err)
		}
		accept := domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}
		if _, err := f.s.Review(f.ctx, f.scope, task.ID, accept, key("accept before valid check")); !errors.Is(err, domain.Conflict) {
			t.Errorf("accepted before verification: %v", err)
		}
		input.Evidence = "查看所提交的固定版本并与原验收条件对照"
		verified, err := f.s.Verify(f.ctx, f.scope, task.ID, input, key("independent check"))
		if err != nil || verified.VerifierID != domain.LocalUser || verified.VerifierID == sub.SubmittedBy || verified.SubmissionID != sub.ID || verified.Evidence != input.Evidence {
			t.Fatalf("recorded verification %+v: %v", verified, err)
		}
		detail, err := f.s.Task(f.ctx, f.scope, task.ID)
		if err != nil || detail.Status != domain.TaskSubmitted {
			t.Fatalf("verification changed the review state: %+v %v", detail, err)
		}
		review, err := f.s.Review(f.ctx, f.scope, task.ID, accept, key("human accepts verified work"))
		if err != nil || review.ReviewedBy != domain.LocalUser || review.SubmissionID != sub.ID {
			t.Fatalf("human review %+v: %v", review, err)
		}
	})

	t.Run("ordinary task", func(t *testing.T) {
		f, task, sub := submitForVerification(t, false, false)
		accept := domain.ReviewInput{SubmissionID: sub.ID, Outcome: domain.ReviewAccepted}
		if _, err := f.s.Review(f.ctx, f.scope, task.ID, accept, key("accept ordinary task")); err != nil {
			t.Fatal(err)
		}
	})
}

func submitForVerification(t *testing.T, required, byMember bool) (fixture, domain.Task, domain.Submission) {
	t.Helper()
	f := newFixture(t)
	member := f.member(t, "交付成员", domain.Permanent)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "交付确定结果", Acceptance: "可核对交付结果",
		AssigneeMemberID: member.ID, VerificationRequired: required}, key("create verification draft"))
	if err != nil {
		t.Fatal(err)
	}
	authorized := make(chan domain.Decision, 1)
	submitted := make(chan domain.Submission, 1)
	runError := make(chan error, 1)
	f.p.run = func(ctx context.Context, request domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		receipt, err := func() (domain.ExecutionReceipt, error) {
			at := time.Now().UTC()
			if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
				return domain.ExecutionReceipt{}, err
			}
			identity, err := f.s.AuthenticateMember(ctx, request.MCPToken)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			if identity.TaskID == "" {
				tool := domain.ToolProposeDecisionInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "propose"}, TaskID: task.ID, Question: "确认允许执行此任务"}
				result, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: domain.ToolProposeTaskDecision, Input: tool, PayloadSHA256: key("propose").PayloadSHA256})
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
				authorized <- result.(domain.Decision)
			} else if byMember {
				tool := domain.ToolSubmitInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "submitted"}, TaskID: task.ID, Summary: "交付固定结果"}
				result, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: domain.ToolSubmitResult, Input: tool, PayloadSHA256: key("submitted").PayloadSHA256})
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
				submitted <- result.(domain.Submission)
			} else {
				result, err := f.s.Submit(ctx, f.scope, task.ID, domain.SubmissionInput{AttemptID: identity.AttemptID, Summary: "交付固定结果"}, key("local submission"))
				if err != nil {
					return domain.ExecutionReceipt{}, err
				}
				submitted <- result
			}
			return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, NativeSessionID: "native", AcceptedAt: &at, FinishedAt: &at}, nil
		}()
		if err != nil {
			runError <- err
		}
		return receipt, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{ThreadID: task.ThreadID, Routing: domain.RouteDirect, RecipientMemberIDs: []domain.ID{member.ID},
		Content: "讨论此草稿，先提请授权"}, key("ask about draft"))
	var decision domain.Decision
	select {
	case decision = <-authorized:
	case err := <-runError:
		t.Fatal(err)
	case <-time.After(4 * time.Second):
		t.Fatal("未收到草稿授权请求")
	}
	approve := 0
	if _, err := f.s.AnswerDecision(f.ctx, decision.ID, domain.AnswerInput{Version: decision.Version, OptionIndex: &approve}, key("approve draft")); err != nil {
		t.Fatal(err)
	}
	select {
	case sub := <-submitted:
		return f, task, sub
	case err := <-runError:
		t.Fatal(err)
	case <-time.After(4 * time.Second):
		t.Fatal("未收到任务提交")
	}
	return f, task, domain.Submission{}
}
