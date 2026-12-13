package platform_test

import (
	"context"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func submitTaskFixture(t *testing.T, byMember bool) (fixture, domain.Task, domain.Submission) {
	t.Helper()
	f := newFixture(t)
	member := f.member(t, "交付成员", domain.Permanent)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "交付确定结果", Acceptance: "可核对交付结果",
		AssigneeMemberID: member.ID}, key("create draft"))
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
				tool := domain.ToolSubmitInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "submitted"}, Summary: "交付固定结果"}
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
	f.message(t, domain.MessageInput{RecipientMemberIDs: []domain.ID{member.ID},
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
