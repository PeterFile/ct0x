package platform_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type elapsedBudgetStore struct {
	domain.Store
	shifted atomic.Bool
}

func (s *elapsedBudgetStore) Update(ctx context.Context, fn func(domain.Transaction) error) error {
	return s.Store.Update(ctx, func(tx domain.Transaction) error {
		return fn(elapsedBudgetTransaction{Transaction: tx, shifted: &s.shifted})
	})
}

type elapsedBudgetTransaction struct {
	domain.Transaction
	shifted *atomic.Bool
}

func (tx elapsedBudgetTransaction) InsertTurn(turn domain.Turn) error {
	if tx.shifted.CompareAndSwap(false, true) {
		turn.CreatedAt = turn.CreatedAt.Add(-31 * time.Minute)
	}
	return tx.Transaction.InsertTurn(turn)
}

func TestElapsedBudgetStopsDerivedWakeups(t *testing.T) {
	f := newFixture(t)
	a, b := f.member(t, "导出开发", domain.Permanent), f.member(t, "兼容验证", domain.Permanent)
	s, err := platform.New(f.serviceConfig, &elapsedBudgetStore{Store: f.db}, f.p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f.s = s
	if _, err := s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Enabled: true,
		DiscussionBudget: 5, MaxInviteHops: 2, CoordinatorMemberID: a.ID, AllowPreparation: true}, key("enable discussion")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{DefaultChatMemberID: &a.ID}, key("set default")); err != nil {
		t.Fatal(err)
	}
	identities := make(chan domain.ExecutionIdentity, 4)
	releases := make(chan struct{}, 4)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "offline-budget"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		identity, err := s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		identities <- identity
		select {
		case <-releases:
		case <-ctx.Done():
			return domain.ExecutionReceipt{}, ctx.Err()
		}
		end := time.Now().UTC()
		return domain.ExecutionReceipt{Process: process, NativeSessionID: "offline-budget", AcceptedAt: &at,
			FinishedAt: &end, Text: "已记录", State: domain.RunSucceeded}, nil
	}
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	nextIdentity := func() domain.ExecutionIdentity {
		t.Helper()
		select {
		case identity := <-identities:
			return identity
		case <-time.After(12 * time.Second):
			t.Fatal("missing bound model run")
			return domain.ExecutionIdentity{}
		}
	}
	invite := func(identity domain.ExecutionIdentity, k string) domain.MessageResult {
		t.Helper()
		request := domain.ToolSendMessageInput{ToolWrite: domain.ToolWrite{IdempotencyKey: k},
			Content: "请核对 CSV 表头", RecipientMemberIDs: []domain.ID{b.ID}}
		got, err := s.CallMemberTool(f.ctx, identity,
			domain.MemberCall{Name: domain.ToolSendMessage, Input: request, PayloadSHA256: key(k).PayloadSHA256})
		if err != nil {
			t.Fatal(err)
		}
		return got.(domain.MessageResult)
	}
	root := f.message(t, domain.MessageInput{Content: "请讨论 CSV 修复"}, key("old run"))
	if left, ok := promptBudget(t, nextRun(t, f.p))["shared_runtime_seconds_left"]; !ok || left != 0 {
		t.Fatalf("超时后累计运行秒数应剩 0，得到 %d，存在 %v", left, ok)
	}
	if result := invite(nextIdentity(), "expired root invite"); len(result.Deliveries) != 0 {
		t.Fatalf("elapsed root still scheduled a derived wakeup: %+v", result)
	}
	notices, err := s.History(f.ctx, f.scope, domain.HistoryQuery{Text: "累计运行时长已达上限"})
	if err != nil || len(notices.Items) != 1 || notices.Items[0].ReplyToMessageID != root.Message.ID {
		t.Fatalf("missing durable time-budget notice for root: %+v %v", notices, err)
	}
	releases <- struct{}{}
	f.message(t, domain.MessageInput{Content: "另问一条 CSV 问题"}, key("new root"))
	if result := invite(nextIdentity(), "fresh root invite"); len(result.Deliveries) != 1 || result.Deliveries[0].RecipientMemberID != b.ID {
		t.Fatalf("unrelated root did not receive its own budget: %+v", result)
	}
	releases <- struct{}{}
	releases <- struct{}{}
}
