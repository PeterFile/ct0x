package platform

import (
	"agentworkspace/internal/domain"
	"testing"
	"time"
)

func TestModelRanking(t *testing.T) {
	status := domain.ProviderStatus{DriverSpec: domain.DriverSpec{ID: "codex"}, Install: domain.InstallPresent}
	report := domain.BudgetReport{Limits: []domain.BudgetBalance{{RemainingUSD: 1}, {RemainingUSD: 0.5}}}
	policy := domain.ModelSelection{ProviderID: "codex", Strategy: domain.QualityFirst}
	for _, item := range []struct {
		name string
		cost float64
	}{{"unpriced", 0}, {"incompatible", 1}, {"large", 800}, {"standard", 350}, {"small", 80}, {"tiny", 80}, {"subscription", 0}} {
		m := domain.ProviderModel{ID: item.name, ThinkingLevels: []string{"high"}}
		if item.name == "incompatible" {
			m.ThinkingLevels = []string{"low"}
		}
		status.Models = append(status.Models, m)
		policy.Options = append(policy.Options, domain.ModelOption{Model: item.name, Subscription: item.name == "subscription"})
		if item.cost > 0 {
			report.Rates = append(report.Rates, domain.BudgetRate{ProviderID: "codex", Model: item.name, InputTokens: 1000, InputUSDPerMillion: item.cost})
		}
	}
	for _, tc := range []struct {
		strategy  domain.ModelStrategy
		available bool
		model     string
	}{{domain.QualityFirst, false, "standard"}, {domain.CostFirst, false, "small"}, {domain.QualityFirst, true, "subscription"}} {
		policy.Strategy = tc.strategy
		chosen, err := chooseModel(policy, report, status, "high", tc.available)
		if err != nil || chosen.Model != tc.model {
			t.Fatalf("选模结果 %+v %v，预期 %s", chosen, err, tc.model)
		}
	}
	at := time.Now().UTC()
	q := domain.AccountQuota{Status: "ok", UpdatedAt: at, Windows: []domain.QuotaWindow{{Key: "five_hour", UsedPercent: 30}}}
	if !subscriptionAvailable(q, at) || subscriptionAvailable(q, at.Add(20*time.Minute)) {
		t.Fatal("额度时效错误")
	}
	q.Windows = append(q.Windows, domain.QuotaWindow{Key: "seven_day", UsedPercent: 100})
	if subscriptionAvailable(q, at) {
		t.Fatal("周额度已用尽")
	}
}

func TestModelRankingUsesConnectionCandidates(t *testing.T) {
	status := domain.ProviderStatus{
		DriverSpec: domain.DriverSpec{ID: "orbit", Capabilities: domain.DriverCapabilities{ConnectionConfig: true}},
		Install:    domain.InstallPresent,
		Connection: domain.ProviderConnection{Candidates: []domain.ModelCandidate{
			{ConnectionModel: domain.ConnectionModel{Provider: "upstream", Model: "family/large"}},
		}},
	}
	policy := domain.ModelSelection{ProviderID: status.ID, Strategy: domain.QualityFirst}
	report := domain.BudgetReport{}
	for _, id := range []string{"other/family/large", "upstream/family/large"} {
		policy.Options = append(policy.Options, domain.ModelOption{Model: id})
		report.Rates = append(report.Rates, domain.BudgetRate{ProviderID: status.ID, Model: id, InputTokens: 1000, InputUSDPerMillion: 1})
	}
	if chosen, err := chooseModel(policy, report, status, "", false); err != nil || chosen.Model != "upstream/family/large" {
		t.Fatalf("wrong model selected for the connection: %+v, %v", chosen, err)
	}
	status.Capabilities.ConnectionConfig = false
	if _, err := chooseModel(policy, report, status, "", false); err == nil {
		t.Fatal("disabled connection still supplied models")
	}
}
