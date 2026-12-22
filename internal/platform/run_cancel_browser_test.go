package platform_test

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRunCancelBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_LOG_CANCEL_E2E") != "1" {
		t.Skip("设置 AW_RUN_LOG_CANCEL_E2E=1 核对日志中的取消请求和执行回执")
	}
	f := newFixture(t)
	worker := f.member(t, "记录核验员", domain.Permanent)
	setChatDefault(t, f, worker.ID, "log cancel default")
	stop := make(chan struct{})
	var signals atomic.Int32
	f.p.cancelRun = func(providerID string, id domain.ProcessIdentity, claim string) error {
		if providerID != worker.ProviderID || id != process || claim == "" {
			t.Errorf("取消未指向本轮服务商与进程")
		}
		if signals.Add(1) == 1 {
			close(stop)
		}
		return nil
	}
	f.p.run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		start := time.Now().UTC()
		result := domain.ExecutionReceipt{Process: process, State: domain.RunUnknown, NativeSessionID: "fixture", AcceptedAt: &start}
		for _, event := range []domain.ProviderEvent{
			{Process: &process}, {NativeSessionID: "fixture", AcceptedAt: &start},
			{Activity: &domain.ProviderActivity{Phase: domain.LiveThinking}},
		} {
			if err := emit(event); err != nil {
				return result, err
			}
		}
		select {
		case <-stop:
		case <-ctx.Done():
			return result, ctx.Err()
		}
		runs, err := f.s.AgentRuns(ctx, f.scope, "", domain.PageQuery{})
		if err != nil || len(runs.Items) != 1 || runs.Items[0].State != domain.RunCancelRequested || runs.Items[0].Receipt != nil {
			t.Errorf("停止信号前须持久化取消请求，不能提前结算")
		}
		finish := time.Now().UTC()
		result.State, result.FinishedAt = domain.RunAborted, &finish
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runChatBrowser(t, f.s, os.Getenv("AW_LOG_CANCEL_EVIDENCE"), "log-cancel")
	runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 || signals.Load() != 1 {
		t.Fatalf("应有一次运行和一次取消，实际 %d、%d，错误 %v", len(runs.Items), signals.Load(), err)
	}
	run := runs.Items[0]
	if run.State != domain.RunAborted || run.Receipt == nil || run.Receipt.State != domain.RunAborted || run.CancelRequestedAt == nil || run.Reply != nil {
		t.Fatalf("取消后的终态不相符，状态 %s，有回执 %t，有回复 %t", run.State, run.Receipt != nil, run.Reply != nil)
	}
}
