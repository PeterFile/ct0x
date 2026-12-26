package platform_test

import (
	"context"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type routedInspectionProvider struct {
	domain.Provider
	providerID string
	t          *testing.T
}

func (p routedInspectionProvider) Inspect(ctx context.Context, providerID string, identity domain.ProcessIdentity) (domain.ProcessState, error) {
	if providerID != p.providerID || identity != process {
		p.t.Errorf("核验发给了错误的执行端 %q %+v", providerID, identity)
		return domain.ProcessMismatch, domain.PreconditionFailed
	}
	return p.Provider.Inspect(ctx, providerID, identity)
}

func TestBackupProviderCancellationAndRecovery(t *testing.T) {
	for _, phase := range []string{"before process", "after process"} {
		t.Run(phase, func(t *testing.T) {
			f, member, policy, adapter := routingFixture(t)
			policy.AutoAccount, policy.Accounts = false, nil
			if _, err := f.s.SaveRouting(f.ctx, policy, key("provider only")); err != nil {
				t.Fatal(err)
			}
			allowed := false
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex"},
					Status: "ok", UpdatedAt: time.Now().UTC(), OrdinaryUsageAllowed: &allowed})
			}); err != nil {
				t.Fatal(err)
			}
			var cancelled string
			f.p.cancelRun = func(providerID string, id domain.ProcessIdentity, claim string) error {
				if providerID != "claude" || id != process {
					t.Errorf("取消发给了错误的执行端 %q %+v", providerID, id)
				}
				cancelled = claim
				return nil
			}
			f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				runs, err := f.s.AgentRuns(ctx, f.scope, member.ID, domain.PageQuery{})
				if err != nil || len(runs.Items) != 1 {
					t.Errorf("没找到正在启动的轮次 %v", err)
					return domain.ExecutionReceipt{}, domain.PreconditionFailed
				}
				if phase == "after process" {
					if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
						return domain.ExecutionReceipt{}, err
					}
				}
				if _, err := f.s.CancelAttempt(ctx, f.scope.ProjectID, runs.Items[0].ID, key("cancel")); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if phase == "before process" {
					if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
						return domain.ExecutionReceipt{}, err
					}
				}
				if cancelled == "" || cancelled != req.ClaimToken {
					t.Error("进程回调或取消请求返回时未收到当前轮次的取消信号")
				}
				receipt := domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}
				if phase == "before process" {
					receipt.WriteEvidence = domain.WriteInputNotSent
				}
				return receipt, nil
			}
			f.message(t, domain.MessageInput{Content: "切换备用服务商", RecipientMemberIDs: []domain.ID{member.ID}}, key("send"))
			if req := nextRun(t, f.p); req.ProviderID != "claude" || member.ProviderID != "codex" {
				t.Fatalf("未使用备用服务商 %q", req.ProviderID)
			}
			run := waitProviderRun(t, f, member.ID, domain.RunUnknown)
			if err := f.s.Close(); err != nil {
				t.Fatal(err)
			}
			f.p.inspect.Store(domain.ProcessAbsent)
			s, err := platform.New(f.serviceConfig, f.db, routedInspectionProvider{adapter, "claude", t})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			f.s = s
			if phase == "before process" {
				if err := s.Start(f.ctx); err != nil {
					t.Fatal(err)
				}
			} else {
				input := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
				if _, err := s.ReconcileAttempt(f.ctx, f.scope.ProjectID, run.ID, input, key("reconcile")); err != nil {
					t.Fatal(err)
				}
			}
			recovered := waitProviderRun(t, f, member.ID, domain.RunAbortedAfterCrash)
			if phase == "before process" && (recovered.Receipt == nil || recovered.Receipt.WriteEvidence != domain.WriteInputNotSent || recovered.ProcessExitedAt == nil) {
				t.Fatal("自动核对缺少未发送输入或原进程退出的证明")
			}
		})
	}
}

func TestSummaryCompactionRequiresProcessExitAfterSuccess(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "压缩成员", domain.Permanent)
	f.executor = routedInspectionProvider{f.p, "fixture-summary", t}
	f.p.run = noNativeFixture
	startStructuredFixture(t, &f, summaryGatewayFunc(func(ctx context.Context, req platform.SummaryModelRequest) (platform.SummaryModelReceipt, error) {
		if err := req.Bind(domain.ProviderEvent{Process: &process, Selection: domain.ProviderSelection{ID: "fixture-summary"}}); err != nil {
			t.Errorf("登记摘要进程失败 %v", err)
			return platform.SummaryModelReceipt{}, err
		}
		receipt, err := fixtureSummary(ctx, req)
		receipt.Process = process
		return receipt, err
	}))
	_, run := postCompactionHistory(t, f, f.scope, member.ID, "待压缩消息", 19, false)
	if _, err := f.s.CompactSession(f.ctx, f.scope, run.SessionID, key("compact")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].CompactionState == domain.CompactionRequested &&
			page.Items[0].CompactionError != ""
	})
}
