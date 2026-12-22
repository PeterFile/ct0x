package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type routeProvider struct {
	*testProvider
	accountTestCatalog
	compacted chan domain.RunRequest
}

func (p routeProvider) Probe(context.Context) ([]domain.ProviderStatus, error) {
	a, b := installedProvider, installedProvider
	a.DriverSpec, _ = p.Spec("codex")
	b.DriverSpec, _ = p.Spec("claude")
	a.MCPToolRoute, b.MCPToolRoute = true, true
	b.Models = []domain.ProviderModel{{ID: "economy", ThinkingLevels: []string{"low"}}}
	return []domain.ProviderStatus{a, b}, nil
}

func (p routeProvider) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	p.compacted <- req
	return p.testProvider.Compact(ctx, req)
}

func routingFixture(t *testing.T) (fixture, domain.Member, domain.RoutingPolicy, routeProvider) {
	t.Helper()
	f := newFixture(t)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	adapter := routeProvider{f.p, testBuiltinRegistry(t, nil, t.TempDir()), make(chan domain.RunRequest, 2)}
	s, err := platform.New(f.serviceConfig, f.db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	t.Cleanup(func() { _ = s.Close() })
	member, err := s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "成员", ProviderID: "codex", Model: "base", Role: "测试", Lifecycle: domain.Permanent}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetQuotaSettings(f.ctx, domain.QuotaSettings{Threshold: 80}, key("offline")); err != nil {
		t.Fatal(err)
	}
	if err = s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	account := func(id, label, filename string) domain.ID {
		a, err := s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: id, Label: label}, key("create "+label))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(f.serviceConfig.DataDir, "accounts", string(a.ID), filename), []byte(`{"sample":"fixture"}`), 0600); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	backup := account("codex", "备用", "auth.json")
	other := account("claude", "替补", ".credentials.json")
	policy := domain.RoutingPolicy{MemberID: member.ID, AutoAccount: true, Accounts: []domain.ID{backup}, AutoProvider: true, Providers: []domain.BackupProvider{{ProviderID: "claude", AccountID: other, Model: "economy", ThinkingLevel: "low"}}}
	report, err := s.SaveRouting(f.ctx, policy, key("routing"))
	if err != nil || len(report.Items) != 1 || report.Items[0].Revision != 1 {
		t.Fatalf("保存备用选项失败：%v %+v", err, report)
	}
	return f, member, report.Items[0].RoutingPolicy, adapter
}

func TestRoutingQuotaAndAccountLifetime(t *testing.T) {
	f, m, policy, adapter := routingFixture(t)
	send := func(text string) domain.RunRequest {
		f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{m.ID}}, key(text))
		req := nextRun(t, f.p)
		waitFor(t, func() bool {
			runs, err := f.s.AgentRuns(f.ctx, f.scope, m.ID, domain.PageQuery{})
			return err == nil && len(runs.Items) > 0 && runs.Items[0].SessionID == req.SessionID && runs.Items[0].State == domain.RunSucceeded
		})
		return req
	}
	first := send("记住红色")
	if first.AccountID != "" || first.ProviderID != "codex" {
		t.Fatal("主账号应优先")
	}
	quota := func(id domain.ID, revision int64, used float64, reset time.Time) {
		t.Helper()
		if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
			return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex", AccountID: id}, AuthRevision: revision, Status: "ok", UpdatedAt: time.Now().UTC(), Windows: []domain.QuotaWindow{{Key: "five_hour", UsedPercent: used, ResetsAt: &reset}}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	quota("", 0, 100, time.Now().Add(time.Hour))
	second := send("第一轮切换")
	if second.AccountID != policy.Accounts[0] || second.Model != "base" || second.SessionID == first.SessionID || second.NativeSessionID != "" || !strings.Contains(second.Prompt, "记住红色") {
		t.Fatal("同服务商切换未隔离原生会话或未保留历史")
	}
	if _, err := f.s.UpdateProviderAccount(f.ctx, policy.Accounts[0], domain.ProviderAccountUpdate{Revision: 1, Reauth: true}, key("new-auth")); err != nil {
		t.Fatal(err)
	}
	third := send("第二轮切换")
	if third.AccountID != policy.Providers[0].AccountID || third.ProviderID != "claude" || third.Model != "economy" || third.ThinkingLevel != "low" || third.NativeSessionID != "" || !strings.Contains(third.Prompt, "第一轮切换") {
		t.Fatal("重新登录后未排除未授权的新身份")
	}
	if _, err := f.s.CompactSession(f.ctx, f.scope, third.SessionID, key("compact")); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-adapter.compacted:
		if req.AccountID != third.AccountID || req.ProviderID != third.ProviderID || req.Model != third.Model {
			t.Fatal("压缩使用了错误身份")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("未压缩备用会话")
	}
	report, err := f.s.Routing(f.ctx)
	if err != nil || report.Items[0].ProviderID != "codex" || !strings.Contains(report.Items[0].LastSwitch, "替补") {
		t.Fatalf("主配置或切换记录错误：%v %+v", err, report)
	}
	quota("", 0, 100, time.Now().Add(-time.Minute))
	if r := send("重置恢复"); r.AccountID != "" || r.ProviderID != "codex" {
		t.Fatal("已过期窗口仍阻止主账号")
	}
}

func TestRoutingOnlyRetriesUnacceptedExhaustion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		outcome  domain.ModelOutcome
		accepted bool
		second   string
	}{
		{"account", domain.ModelQuotaExhausted, false, "codex"},
		{"shared", domain.ModelOrganizationSpendLimited, false, "claude"},
		{"accepted", domain.ModelQuotaExhausted, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, m, policy, _ := routingFixture(t)
			f.p.run = func(_ context.Context, r domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
				at := time.Now().UTC()
				if r.AccountID == "" {
					receipt := domain.ExecutionReceipt{State: domain.RunNotStarted, Provider: &domain.ProviderRunEvidence{Outcome: tc.outcome}}
					if tc.accepted {
						receipt.State, receipt.AcceptedAt, receipt.Process = domain.RunFailed, &at, process
						if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
							return receipt, err
						}
						return receipt, emit(domain.ProviderEvent{AcceptedAt: &at})
					}
					return receipt, nil
				}
				if err := emit(domain.ProviderEvent{Process: &process}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				if err := emit(domain.ProviderEvent{AcceptedAt: &at}); err != nil {
					return domain.ExecutionReceipt{}, err
				}
				return domain.ExecutionReceipt{State: domain.RunSucceeded, AcceptedAt: &at, Process: process, Text: "完成"}, nil
			}
			f.message(t, domain.MessageInput{Content: "只执行一次", RecipientMemberIDs: []domain.ID{m.ID}}, key("send"))
			first := nextRun(t, f.p)
			if first.AccountID != "" {
				t.Fatal("首次未使用主账号")
			}
			if tc.accepted {
				turn := waitProviderRun(t, f, m.ID, domain.RunFailed)
				if err := f.db.View(f.ctx, func(r domain.Reader) error {
					w, err := r.Wakeup(turn.WakeupID)
					if err == nil && (w.RetryCount != 0 || w.State != domain.WakeupSettled) {
						t.Error("已接收的请求被重试")
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
				return
			}
			second := nextRun(t, f.p)
			expected := policy.Accounts[0]
			if tc.second == "claude" {
				expected = policy.Providers[0].AccountID
			}
			if second.ProviderID != tc.second || second.AccountID != expected || second.SessionID == first.SessionID {
				t.Fatalf("未正确选择备用服务商：%s", second.ProviderID)
			}
			waitProviderRun(t, f, m.ID, domain.RunSucceeded)
		})
	}
}

func TestRoutingPolicyValidationAndRefusal(t *testing.T) {
	f, m, policy, _ := routingFixture(t)
	stale := policy
	stale.Revision = 0
	if _, err := f.s.SaveRouting(f.ctx, stale, key("stale")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("过期顺序可写入：%v", err)
	}
	bad := policy
	bad.Accounts = []domain.ID{policy.Providers[0].AccountID}
	if _, err := f.s.SaveRouting(f.ctx, bad, key("bad")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("无效备用项：%v", err)
	}
	if _, err := f.s.SaveRouting(f.ctx, domain.RoutingPolicy{MemberID: m.ID, Revision: policy.Revision}, key("off")); err != nil {
		t.Fatal(err)
	}
	available := false
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex"}, Status: "ok", UpdatedAt: time.Now().UTC(), OrdinaryUsageAllowed: &available})
	}); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "等待重置", RecipientMemberIDs: []domain.ID{m.ID}}, key("send"))
	turn := waitProviderRun(t, f, m.ID, domain.RunNotStarted)
	if len(f.p.runs) != 0 || !strings.Contains(turn.Reason, "额度不足") {
		t.Fatalf("未能在发送前阻止执行：%s", turn.Reason)
	}
}

func TestRoutingBackupUsesActualBudgetAndOrigin(t *testing.T) {
	f, m, policy, _ := routingFixture(t)
	cfg := budgetConfig()
	cfg.Rates[0].ProviderID, cfg.Rates[0].Model = "claude", "economy"
	if _, err := f.s.SaveBudgets(f.ctx, cfg, key("rates")); err != nil {
		t.Fatal(err)
	}
	blocked := false
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex"}, Status: "ok", UpdatedAt: time.Now().UTC(), OrdinaryUsageAllowed: &blocked})
	}); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r, err := noNativeFixture(ctx, req, emit)
		select {
		case <-release:
		case <-ctx.Done():
			return r, ctx.Err()
		}
		return r, err
	}
	id := f.message(t, domain.MessageInput{Content: "核对预留费用", RecipientMemberIDs: []domain.ID{m.ID}}, key("budget-request")).Message.ID
	req := nextRun(t, f.p)
	report, err := f.s.Budgets(f.ctx)
	if err != nil || report.Limits[0].ReservedUSD != .2 || req.ProviderID != "claude" || req.AccountID != policy.Providers[0].AccountID {
		t.Fatalf("未按实际服务商预留费用：%v %+v", err, report)
	}
	close(release)
	turn := waitForContextRun(t, f, f.scope, m.ID, id)
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		actual, err := r.TurnRoute(turn.ID)
		if err == nil && (actual.ProviderID != "claude" || actual.AccountID != req.AccountID || actual.Model != "economy") {
			t.Errorf("实际路线记录错误：%+v", actual)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRoutingSkipsLoggedOutBackupAndPaidOverflow(t *testing.T) {
	f, m, policy, _ := routingFixture(t)
	at := time.Now().UTC()
	allowed := true
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex"}, Status: "ok", UpdatedAt: at, OrdinaryUsageAllowed: &allowed, Windows: []domain.QuotaWindow{{Key: "seven_day", UsedPercent: 100}}}); err != nil {
			return err
		}
		return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex", AccountID: policy.Accounts[0]}, AuthRevision: 1, Status: "login", CheckedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "检查登录状态", RecipientMemberIDs: []domain.ID{m.ID}}, key("logout"))
	req := nextRun(t, f.p)
	if req.AccountID != policy.Providers[0].AccountID {
		t.Fatalf("不应使用耗尽或已登出的账号 %s", req.AccountID)
	}
	waitProviderRun(t, f, m.ID, domain.RunSucceeded)
}

func TestRoutingLoginIsNotExhaustion(t *testing.T) {
	f, m, policy, _ := routingFixture(t)
	id := policy.Accounts[0]
	active := true
	if _, err := f.s.UpdateProviderAccount(f.ctx, id, domain.ProviderAccountUpdate{Revision: 1, Default: &active}, key("primary")); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex", AccountID: id}, AuthRevision: 1, Status: "login", CheckedAt: time.Now().UTC()})
	}); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "不可跨服务商", RecipientMemberIDs: []domain.ID{m.ID}}, key("request"))
	req := nextRun(t, f.p)
	if req.AccountID != id || req.ProviderID != "codex" {
		t.Fatalf("登录异常不应切换到 %s", req.ProviderID)
	}
	waitProviderRun(t, f, m.ID, domain.RunSucceeded)
}
