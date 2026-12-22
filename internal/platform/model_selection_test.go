package platform_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type modelChoiceAdapter struct{ routeProvider }

func (p modelChoiceAdapter) Probe(ctx context.Context) ([]domain.ProviderStatus, error) {
	statuses, err := p.routeProvider.Probe(ctx)
	statuses[0].Models = []domain.ProviderModel{{ID: "base"}, {ID: "pro"}, {ID: "small"}, {ID: "included"}, {ID: "hidden", IsHidden: true}}
	return statuses, err
}

func TestModelSelection(t *testing.T) {
	f := newFixture(t)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	adapter := modelChoiceAdapter{routeProvider{f.p, testBuiltinRegistry(t, nil, t.TempDir()), make(chan domain.RunRequest, 1)}}
	s, err := platform.New(f.serviceConfig, f.db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	t.Cleanup(func() { _ = s.Close() })
	member, err := s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "选模成员", ProviderID: "codex", Model: "base", Role: "测试", Lifecycle: domain.Permanent}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetQuotaSettings(f.ctx, domain.QuotaSettings{Threshold: 80}, key("offline")); err != nil {
		t.Fatal(err)
	}
	if err = s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	rate := func(model string, unit float64) domain.BudgetRate {
		return domain.BudgetRate{ProviderID: "codex", Model: model, InputUSDPerMillion: unit, InputTokens: 1000, OutputTokens: 1000}
	}
	cfg := domain.BudgetConfig{
		Limits:     []domain.BudgetLimit{{Scope: domain.WorkspaceBudget, LimitUSD: 1}},
		Rates:      []domain.BudgetRate{rate("pro", 1200), rate("base", 350), rate("small", 80)},
		Selections: []domain.ModelSelection{{ProviderID: "codex", MemberID: member.ID, Strategy: domain.QualityFirst, Options: []domain.ModelOption{{Model: "pro"}, {Model: "base"}, {Model: "small"}}}},
	}
	save := func(k string) {
		t.Helper()
		report, err := s.SaveBudgets(f.ctx, cfg, key(k))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Revision = report.Revision
	}
	run := func(text, model string) domain.RunRequest {
		t.Helper()
		trigger := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
		req := nextRun(t, f.p)
		if req.Model != model || req.ProviderID != "codex" {
			t.Fatalf("expected %s, got %s %s", model, req.Model, req.ProviderID)
		}
		waitForContextRun(t, f, f.scope, member.ID, trigger.Message.ID)
		return req
	}
	save("quality")
	if path := os.Getenv("AW_SELECTION_EVIDENCE"); path != "" {
		verifyUsageBrowser(t, f, "model-selection", path)
		return
	}
	first := run("最合适的模型", "base")
	cfg.Selections[0].Strategy = domain.CostFirst
	save("cost")
	second := run("最低费用", "small")
	if second.SessionID == first.SessionID || second.NativeSessionID != "" {
		t.Fatal("切换模型后复用了旧模型会话")
	}
	if _, err = s.CompactSession(f.ctx, f.scope, second.SessionID, key("compact")); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-adapter.compacted:
		if req.Model != "small" {
			t.Fatal("压缩未使用实际模型")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("没有压缩选定模型的会话")
	}
	report, err := s.Budgets(f.ctx)
	if err != nil || report.Limits[0].EstimatedUSD != .13803 || report.Limits[0].ReservedUSD != 0 {
		t.Fatalf("实际模型费用有误 %+v %v", report, err)
	}
	cfg.Selections[0].Options = []domain.ModelOption{{Model: "included", Subscription: true}}
	save("subscription")
	f.message(t, domain.MessageInput{Content: "额度未知", RecipientMemberIDs: []domain.ID{member.ID}}, key("block"))
	waitBudgetStop(t, f, member.ID, "候选模型")
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		return tx.SaveAccountQuota(domain.AccountQuota{QuotaTarget: domain.QuotaTarget{ProviderID: "codex"}, Status: "ok", UpdatedAt: time.Now().UTC(), Windows: []domain.QuotaWindow{{Key: "five_hour", UsedPercent: 30}}})
	}); err != nil {
		t.Fatal(err)
	}
	run("仅订阅", "included")
	report, err = s.Budgets(f.ctx)
	if err != nil || report.Limits[0].EstimatedUSD != .13803 || len(report.Pending) != 0 {
		t.Fatalf("订阅折算被当作新增支出 %+v %v", report, err)
	}
	if r, err := s.Routing(f.ctx); err != nil || !strings.Contains(r.Items[0].LastSwitch, "included") || r.Items[0].Model != "base" {
		t.Fatalf("运行模型或固定策略有误 %+v %v", r, err)
	}
	cfg.Selections[0].Options = []domain.ModelOption{{Model: "hidden"}}
	if _, err := s.SaveBudgets(f.ctx, cfg, key("invalid")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("隐藏模型应拒绝 %v", err)
	}
	cfg.Selections = []domain.ModelSelection{}
	save("fixed")
	run("恢复原模型", "base")
}
