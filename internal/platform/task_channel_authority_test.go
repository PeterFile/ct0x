package platform_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestChannelTaskCSVHandoverAndWorkInput(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "A", domain.Permanent)
	buddy := f.member(t, "B", domain.Permanent)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.ReadOnlyCollab, Enabled: true,
		AllowPreparation: true, AllowAutoText: true, CoordinatorMemberID: owner.ID}, key("csv policy")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &owner.ID}, key("default A")); err != nil {
		t.Fatal(err)
	}

	type result struct {
		out domain.MessageResult
		err error
	}
	opened := make(chan result, 1)
	var source domain.ID
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if err := emit(domain.ProviderEvent{AcceptedAt: &at, NativeSessionID: "csv"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		if source != "" {
			identity, err := f.s.AuthenticateMember(ctx, req.MCPToken)
			if err != nil {
				return domain.ExecutionReceipt{}, err
			}
			if identity.MemberID == owner.ID && identity.TaskID == "" {
				input := domain.ToolCreateTaskInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "propose csv work"},
					SourceMessageID: source, Title: "修复旧版 CSV 导出列顺序", AcceptanceQuote: "必须兼容旧版 CSV"}
				reply, err := f.s.CallMemberTool(ctx, identity, domain.MemberCall{Name: domain.ToolCreateTask, Input: input, PayloadSHA256: key("csv proposed input").PayloadSHA256})
				switch {
				case err == nil:
					opened <- result{out: reply.(domain.MessageResult)}
				case !errors.Is(err, domain.Forbidden):
					opened <- result{err: err}
				}
			}
		}
		return domain.ExecutionReceipt{Process: process, State: domain.RunSucceeded, NativeSessionID: "csv", AcceptedAt: &at, FinishedAt: &at}, nil
	}
	request := f.message(t, domain.MessageInput{Content: "请开始修复导出列顺序，必须兼容旧版 CSV"}, key("csv original")).Message
	source = request.ID
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}

	var work domain.Task
	select {
	case admitted := <-opened:
		if admitted.err != nil || admitted.out.Task == nil || admitted.out.Decision != nil {
			t.Fatalf("CSV admission: %+v", admitted)
		}
		work = *admitted.out.Task
	case <-time.After(5 * time.Second):
		t.Fatal("CSV proposal was not admitted from the chat turn")
	}
	if work.AssigneeMemberID != owner.ID || work.Acceptance != "必须兼容旧版 CSV" {
		t.Fatalf("CSV task: %+v", work)
	}
	progress := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "修到哪了？"}, key("csv progress")).Message
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, owner.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.Trigger != nil && run.Trigger.ID == progress.ID {
				if run.TaskID != "" {
					t.Fatalf("progress question entered work lane: %+v", run.Turn)
				}
				return true
			}
		}
		return false
	})
	supplement := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "必须保留表头", ReplyToMessageID: request.ID}, key("csv supplement")).Message
	waitFor(t, func() bool {
		items, err := f.s.WorkInputs(f.ctx, f.scope, work.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		return len(items.Items) == 1 && items.Items[0].SourceMessageID == supplement.ID
	})
	notice := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "A 继续修，@B 知会", RecipientMemberIDs: []domain.ID{buddy.ID}},
		key("csv notify B")).Message
	waitFor(t, func() bool {
		page, err := f.s.AgentRuns(f.ctx, f.scope, buddy.ID, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page.Items {
			if run.Trigger != nil && run.Trigger.ID == notice.ID && run.TaskID == "" {
				return true
			}
		}
		return false
	})
	before, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || before.Assignment == nil || before.Mandate == nil || before.Assignment.MemberID != owner.ID || before.Revision != 2 {
		t.Fatalf("continued original assignment: %+v %v", before, err)
	}

	reassign := f.message(t, domain.MessageInput{TaskID: work.ID, Content: "@B，你接手修", RecipientMemberIDs: []domain.ID{buddy.ID}},
		key("csv takeover")).Message
	var decision domain.Decision
	waitFor(t, func() bool {
		page, err := f.s.PendingDecisions(f.ctx, f.scope, domain.PageQuery{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range page.Items {
			if d.SourceMessageID == reassign.ID && d.TaskID == work.ID && d.Kind == domain.HandoverDecision {
				decision = d
				return true
			}
		}
		return false
	})
	if current, _ := f.s.Task(f.ctx, f.scope, work.ID); current.AssigneeMemberID != owner.ID {
		t.Fatalf("assignment moved before confirmation: %+v", current)
	}
	first := 0
	ans := domain.AnswerInput{Version: decision.Version, OptionIndex: &first}
	if receipt, err := f.s.AnswerDecision(f.ctx, decision.ID, ans, key("csv accept handoff")); err != nil || receipt.Status != domain.DecisionAnswered {
		t.Fatalf("handover confirmation: %+v %v", receipt, err)
	}
	after, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || after.Assignment == nil || after.Mandate == nil || after.Assignment.MemberID != buddy.ID ||
		after.Mandate.AuthorityGeneration != before.Mandate.AuthorityGeneration+1 {
		t.Fatalf("new assignment: %+v %v", after, err)
	}
	if receipt, err := f.s.AnswerDecision(f.ctx, decision.ID, ans, key("csv retry handoff")); err != nil || receipt.Status != domain.DecisionAnswered {
		t.Fatalf("handover replay: %+v %v", receipt, err)
	}
	afterReplay, err := f.s.Task(f.ctx, f.scope, work.ID)
	if err != nil || afterReplay.Assignment == nil || afterReplay.Assignment.ID != after.Assignment.ID {
		t.Fatalf("replay changed the assignment: %v", err)
	}
}
