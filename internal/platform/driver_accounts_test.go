package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
)

type accountDriverFixture struct {
	provider.AgentDriver
	spec domain.DriverSpec
}

func (d accountDriverFixture) Spec() domain.DriverSpec { return d.spec }

func (d accountDriverFixture) Probe(context.Context) (domain.ProviderStatus, error) {
	status := installedProvider
	status.Account = domain.AccountNotRequired
	status.Models = []domain.ProviderModel{{ID: "regular"}, {ID: "included"}}
	return status, nil
}

type accountOnlyDriver struct {
	accountDriverFixture
	checks *atomic.Int64
}

func (d accountOnlyDriver) AccountAuthPresent(_ context.Context, home string) bool {
	d.checks.Add(1)
	data, err := os.ReadFile(filepath.Join(home, d.spec.AccountSpec.CredentialFile))
	return err == nil && string(data) == "signed in"
}

type quotaOnlyDriver struct {
	accountDriverFixture
	read func(string) domain.AccountQuota
}

func (d quotaOnlyDriver) ReadQuota(_ context.Context, home string) (domain.AccountQuota, error) {
	return d.read(home), nil
}

type subscriptionDriver struct {
	accountOnlyDriver
	read func(string) domain.AccountQuota
}

func (d subscriptionDriver) ReadQuota(_ context.Context, home string) (domain.AccountQuota, error) {
	return d.read(home), nil
}

func namedAccountDriver(p *testProvider, id string) accountOnlyDriver {
	return accountOnlyDriver{accountDriverFixture{
		AgentDriver: fixtureAgentDriver{p},
		spec: domain.DriverSpec{
			ID: id, DisplayName: "自定义账号", Transport: "fixture",
			Capabilities: domain.DriverCapabilities{Accounts: true},
			AccountSpec: &domain.AccountSpec{HomeEnvVar: "ORBIT_HOME", CredentialFile: "session.local",
				LoginCommandTemplate: `ORBIT_HOME="$PWD" orbit sign-in`, LoginHint: "在终端完成确认"},
		},
	}, &atomic.Int64{}}
}

func withAccountDrivers(t *testing.T, f fixture, drivers ...provider.AgentDriver) fixture {
	t.Helper()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	r := provider.NewDriverRegistry()
	t.Cleanup(func() { _ = r.Close() })
	for _, d := range drivers {
		if err := r.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	s, err := platform.New(f.serviceConfig, f.db, r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f.s = s
	return f
}

func TestRegisteredAccountsAndQuotaAreIndependent(t *testing.T) {
	f := newFixture(t)
	accounts := namedAccountDriver(f.p, "orbit")
	var reads atomic.Int64
	quota := quotaOnlyDriver{accountDriverFixture{fixtureAgentDriver{f.p}, domain.DriverSpec{
		ID: "meter", DisplayName: "额度", Transport: "fixture", Capabilities: domain.DriverCapabilities{Quota: true},
	}}, func(home string) domain.AccountQuota {
		reads.Add(1)
		if home != "" {
			t.Errorf("unexpected account directory: %q", home)
		}
		return domain.AccountQuota{Status: "ok", Windows: []domain.QuotaWindow{{Key: "five_hour", UsedPercent: 92}}}
	}}
	f = withAccountDrivers(t, f, accounts, quota)
	ctx, s := f.ctx, f.s
	if _, err := s.CreateProviderAccount(ctx, domain.ProviderAccountInput{ProviderID: "meter", Label: "拒绝"}, key("meter")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("quota-only account: %v", err)
	}
	a, err := s.CreateProviderAccount(ctx, domain.ProviderAccountInput{ProviderID: "orbit", Label: "私有账号"}, key("add"))
	if err != nil || a.AuthPresent || !strings.Contains(a.LoginCommand, `ORBIT_HOME="$PWD" orbit sign-in`) || !strings.Contains(a.LoginCommand, string(a.ID)) {
		t.Fatalf("unprobed account: %+v, %v", a, err)
	}
	home := domain.AccountHome(f.serviceConfig.DataDir, a.ID)
	if err := os.WriteFile(filepath.Join(home, "session.local"), []byte("signed in"), 0600); err != nil {
		t.Fatal(err)
	}
	selected := true
	a, err = s.UpdateProviderAccount(ctx, a.ID, domain.ProviderAccountUpdate{Revision: a.Revision, Default: &selected}, key("default"))
	if err != nil || !a.Default || !a.AuthPresent {
		t.Fatalf("account credentials: %+v, %v", a, err)
	}
	report, err := s.Quotas(ctx)
	if err != nil || len(report.Items) != 3 || reads.Load() != 0 {
		t.Fatalf("catalog before probe: %+v, %v", report, err)
	}
	for _, item := range report.Items {
		if item.ProviderID == "orbit" && (item.Status != "unsupported" || item.Default != (item.AccountID == a.ID)) {
			t.Fatalf("account-only target: %+v", item)
		}
	}
	for _, target := range []domain.QuotaTarget{{ProviderID: "orbit"}, {ProviderID: "orbit", AccountID: a.ID}, {ProviderID: "meter", AccountID: a.ID}} {
		if _, err := s.RefreshQuota(ctx, target); !errors.Is(err, domain.Invalid) {
			t.Fatalf("invalid quota target %+v: %v", target, err)
		}
	}
	report, err = s.RefreshQuota(ctx, domain.QuotaTarget{ProviderID: "meter"})
	if err != nil || reads.Load() != 1 || len(report.Alerts) != 1 || report.Alerts[0].ProviderID != "meter" {
		t.Fatalf("unprobed host quota: %+v, %v", report, err)
	}
	f = withAccountDrivers(t, f)
	items, err := f.s.ProviderAccounts(ctx)
	if err != nil || len(items) != 1 || items[0].ID != a.ID || items[0].LoginCommand != "" || items[0].AuthPresent {
		t.Fatalf("account history: %+v, %v", items, err)
	}
	if _, err := f.s.UpdateProviderAccount(ctx, a.ID, domain.ProviderAccountUpdate{Revision: a.Revision, Reauth: true}, key("history")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("history update: %v", err)
	}
	if _, err := f.s.RemoveProviderAccount(ctx, a.ID, a.Revision, key("remove")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("history removal: %v", err)
	}
}

func TestRegisteredQuotaMonitoringAndSubscriptionRoute(t *testing.T) {
	f := newFixture(t)
	var reads atomic.Int64
	primary := quotaOnlyDriver{accountDriverFixture{fixtureAgentDriver{f.p}, domain.DriverSpec{
		ID: "meter", DisplayName: "本机额度", Transport: "fixture", Capabilities: domain.DriverCapabilities{Quota: true},
	}}, func(home string) domain.AccountQuota {
		reads.Add(1)
		return domain.AccountQuota{Status: "ok", Windows: []domain.QuotaWindow{{Key: "five_hour", UsedPercent: 100}}}
	}}
	backup := subscriptionDriver{namedAccountDriver(f.p, "orbit"), func(home string) domain.AccountQuota {
		if home == "" {
			t.Error("queried an account driver without a signed-in host")
			return domain.AccountQuota{Status: "unknown"}
		}
		return domain.AccountQuota{Status: "ok", Windows: []domain.QuotaWindow{{Key: "seven_day", UsedPercent: 12}}}
	}}
	backup.spec.Capabilities.Quota = true
	backup.spec.Capabilities.SubscriptionModels = true
	f = withAccountDrivers(t, f, backup, primary)
	ctx, s := f.ctx, f.s
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		report, err := s.Quotas(ctx)
		return err == nil && len(report.Alerts) == 1 && report.Alerts[0].ProviderID == "meter"
	})
	if reads.Load() != 1 {
		t.Fatalf("automatic quota reads: %d", reads.Load())
	}
	if _, err := s.SetQuotaSettings(ctx, domain.QuotaSettings{Threshold: 80}, key("manual")); err != nil {
		t.Fatal(err)
	}
	m, err := s.SaveMember(ctx, f.scope, "", domain.MemberInput{Name: "成员", Role: "测试", ProviderID: "meter", Model: "regular", Lifecycle: domain.Permanent}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateProviderAccount(ctx, domain.ProviderAccountInput{ProviderID: "orbit", Label: "备用"}, key("add"))
	if err != nil {
		t.Fatal(err)
	}
	home := domain.AccountHome(sDataDir(t, f.serviceConfig.DataDir), a.ID)
	if err := os.WriteFile(filepath.Join(home, "session.local"), []byte("signed in"), 0600); err != nil {
		t.Fatal(err)
	}
	policy := domain.RoutingPolicy{MemberID: m.ID, AutoProvider: true, Providers: []domain.BackupProvider{{ProviderID: "orbit", AccountID: a.ID, Model: "regular"}}}
	if _, err := s.SaveRouting(ctx, policy, key("policy")); err != nil {
		t.Fatal(err)
	}
	cfg := domain.BudgetConfig{Limits: []domain.BudgetLimit{{Scope: domain.WorkspaceBudget, LimitUSD: 1}}, Rates: []domain.BudgetRate{},
		Selections: []domain.ModelSelection{{MemberID: m.ID, ProviderID: "meter", Strategy: domain.QualityFirst,
			Options: []domain.ModelOption{{Model: "included", Subscription: true}}}}}
	if _, err := s.SaveBudgets(ctx, cfg, key("invalid")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("quota-only subscription allowed: %v", err)
	}
	cfg.Selections[0].ProviderID = "orbit"
	if _, err := s.SaveBudgets(ctx, cfg, key("subscription")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefreshQuota(ctx, domain.QuotaTarget{ProviderID: "orbit", AccountID: a.ID}); err != nil {
		t.Fatal(err)
	}
	checks := backup.checks.Load()
	f.message(t, domain.MessageInput{Content: "验证备用账号", RecipientMemberIDs: []domain.ID{m.ID}}, key("send"))
	req := nextRun(t, f.p)
	if req.ProviderID != "orbit" || req.AccountID != a.ID || req.AccountHome != home || req.Model != "included" || backup.checks.Load() != checks+1 {
		t.Fatalf("unexpected backup route: %s %s %s %s, credential checks: %d", req.ProviderID, req.AccountID, req.AccountHome, req.Model, backup.checks.Load()-checks)
	}
	turn := waitProviderRun(t, f, m.ID, domain.RunSucceeded)
	if err := f.db.View(ctx, func(r domain.Reader) error {
		route, err := r.TurnRoute(turn.ID)
		if err == nil && (route.ProviderID != "orbit" || route.AccountID != a.ID || route.Model != "included") {
			t.Errorf("stored route: %+v", route)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "session.local")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte("signed in"), 0600); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "已移除备用凭据", RecipientMemberIDs: []domain.ID{m.ID}}, key("missing"))
	waitBudgetStop(t, f, m.ID, "没有可用的备用账号")
	if backup.checks.Load() != checks+1 {
		t.Error("route preflight called driver authentication for missing credentials")
	}
}
