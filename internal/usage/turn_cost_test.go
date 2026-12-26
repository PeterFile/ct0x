package usage_test

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func twoCallReceipt() domain.UsageReceipt {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	return domain.UsageReceipt{
		ID: "turn", UsageSource: domain.UsageSource{RunID: "turn", TaskID: "task"},
		Calls: []domain.UsageCall{
			{Time: start, Model: "model-a", UsageTokens: domain.UsageTokens{Input: 40, Output: 7, CacheRead: 2, CacheWrite: 4}},
			{Time: start.Add(time.Second), Model: "model-a", UsageTokens: domain.UsageTokens{Input: 80, Output: 14, CacheRead: 4, CacheWrite: 8}},
		},
		Accounting: &domain.InferenceAccounting{Usage: &domain.Usage{InputTokens: 138, OutputTokens: 21, CacheReadTokens: 6}, Complete: true,
			Cost: &domain.MonetaryCost{Amount: "0.004", Currency: "USD", Basis: domain.CostCLIEstimate}},
	}
}

func recordTurn(t *testing.T, receipt domain.UsageReceipt, q domain.UsageQuery) domain.UsageReport {
	t.Helper()
	ledger, err := usage.NewLedger(q)
	if err != nil {
		t.Fatal(err)
	}
	ledger.Record(receipt)
	return ledger.Report()
}

func TestTurnCostAcrossPages(t *testing.T) {
	r := twoCallReceipt()
	q := domain.UsageQuery{PageQuery: domain.PageQuery{Limit: 1}}
	for page := 0; page < 2; page++ {
		report := recordTurn(t, r, q)
		if len(report.Items) != 1 || (report.NextCursor != "") != (page == 0) || report.Items[0].CostUSD != nil || report.Items[0].CostBasis != domain.UsageUnknown || report.Items[0].Kind != "call" {
			t.Fatalf("page %d has unexpected details: %+v", page, report.Page)
		}
		got := report.Totals
		if got.Input != 120 || got.Output != 21 || got.CacheRead != 6 || got.CacheWrite != 12 || got.Calls != 2 || got.Aggregates != 0 || got.UnknownCosts != 2 || got.EstimatedUSD != 0.004 {
			t.Fatalf("page %d whole cost not retained: %+v", page, got)
		}
		q.Before = report.NextCursor
	}
}

func TestTurnCostCoverage(t *testing.T) {
	r := twoCallReceipt()
	part := 0.001
	r.Calls[0].CostUSD = &part
	r.Calls[0].CostBasis = domain.UsageEstimated
	report := recordTurn(t, r, domain.UsageQuery{Model: "model-a"})
	total := report.Totals
	if total.EstimatedUSD != 0.004 || total.TurnCosts.EstimatedUSD != 0.003 || total.TurnCosts.Applied != 1 || total.UnknownCosts != 1 ||
		report.Items[0].CostUSD != nil || report.Items[1].CostUSD == nil || *report.Items[1].CostUSD != part {
		t.Fatalf("partial call prices = %+v", report)
	}
	for _, group := range []string{"project", "channel", "task", "member", "session", "model"} {
		if len(report.Rankings[group]) != 1 || report.Rankings[group][0].UsageTotals != total {
			t.Fatalf("missing turn amount in %s", group)
		}
	}
	if len(report.Days) != 1 || report.Days[0].UsageTotals != total {
		t.Fatalf("daily total = %+v", report.Days)
	}
	r.Calls[1].Model = "model-b"
	r.Calls[1].Time = r.Calls[0].Time.AddDate(0, 0, 1)
	full := recordTurn(t, r, domain.UsageQuery{})
	if full.Totals != total || len(full.Days) != 2 || len(full.Rankings["model"]) != 2 || full.Rankings["task"][0].UsageTotals != total {
		t.Fatalf("mixed turn = %+v", full)
	}
	for i, call := range r.Calls {
		day := full.Days[i].UsageTotals
		byModel := recordTurn(t, r, domain.UsageQuery{Model: call.Model})
		midnight := time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.Local)
		byDay := recordTurn(t, r, domain.UsageQuery{From: midnight, To: midnight})
		want := []float64{part, 0}[i]
		if day.EstimatedUSD != want || day.TurnCosts != (domain.UsageTurnCosts{Partial: 1}) || day != byModel.Totals || day != byDay.Totals || day != byModel.Rankings["model"][0].UsageTotals {
			t.Fatalf("split %d: day=%+v model=%+v query=%+v", i, day, byModel.Totals, byDay.Totals)
		}
	}
	if got := recordTurn(t, r, domain.UsageQuery{Model: "other"}); got.Totals != (domain.UsageTotals{}) || len(got.Items) != 0 {
		t.Fatalf("unrelated model leaked costs: %+v", got)
	}
}

func TestTurnCostBasis(t *testing.T) {
	for _, tc := range []struct {
		basis domain.MonetaryCostBasis
		want  domain.UsageTurnCosts
	}{
		{domain.CostProviderReported, domain.UsageTurnCosts{Applied: 1, ActualUSD: 0.004}},
		{domain.CostRateEstimate, domain.UsageTurnCosts{Applied: 1, EstimatedUSD: 0.004}},
		{domain.CostCLIEstimate, domain.UsageTurnCosts{Applied: 1, EstimatedUSD: 0.004}},
		{domain.CostSubscriptionEquivalent, domain.UsageTurnCosts{Applied: 1, SubscriptionUSD: 0.004}},
	} {
		r := twoCallReceipt()
		r.Accounting.Cost.Basis = tc.basis
		total := recordTurn(t, r, domain.UsageQuery{}).Totals
		if total.TurnCosts != tc.want || total.ActualUSD != tc.want.ActualUSD || total.EstimatedUSD != tc.want.EstimatedUSD || total.SubscriptionUSD != tc.want.SubscriptionUSD {
			t.Errorf("basis=%v got %+v", tc.basis, total)
		}
	}
	r := twoCallReceipt()
	r.Accounting.Cost.Amount = "0"
	if got := recordTurn(t, r, domain.UsageQuery{}).Totals; got.EstimatedUSD != 0 || got.TurnCosts.Applied != 1 || got.UnknownCosts != 2 {
		t.Fatalf("explicit zero = %+v", got)
	}
}

func TestTurnCostUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*domain.UsageReceipt)
		existing float64
		coverage domain.UsageTurnCosts
	}{
		{"currency", func(r *domain.UsageReceipt) { r.Accounting.Cost.Currency = "EUR" }, 0, domain.UsageTurnCosts{Conflicts: 1}},
		{"basis", func(r *domain.UsageReceipt) { r.Accounting.Cost.Basis = domain.CostProviderReported }, 0, domain.UsageTurnCosts{Conflicts: 1}},
		{"below known", func(r *domain.UsageReceipt) { r.Accounting.Cost.Amount = "0.0005" }, 0, domain.UsageTurnCosts{Conflicts: 1}},
		{"invalid", func(r *domain.UsageReceipt) { r.Accounting.Cost.Amount = "NaN" }, 0, domain.UsageTurnCosts{Conflicts: 1}},
		{"incomplete", func(r *domain.UsageReceipt) { r.Accounting.Complete = false }, 0, domain.UsageTurnCosts{Partial: 1}},
		{"missing time", func(r *domain.UsageReceipt) { r.Calls[1].Time = time.Time{} }, 0, domain.UsageTurnCosts{Partial: 1}},
		{"missing calls", func(r *domain.UsageReceipt) { r.Accounting.Usage.OutputTokens++ }, 0, domain.UsageTurnCosts{Partial: 1}},
		{"absent total", func(r *domain.UsageReceipt) { r.Accounting.Cost = nil }, 0, domain.UsageTurnCosts{}},
		{"complete", func(r *domain.UsageReceipt) {
			v := 0.003
			r.Calls[1].CostUSD = &v
			r.Calls[1].CostBasis = domain.UsageEstimated
		}, 0.003, domain.UsageTurnCosts{}},
		{"inconsistent", func(r *domain.UsageReceipt) {
			v := 0.002
			r.Calls[1].CostUSD = &v
			r.Calls[1].CostBasis = domain.UsageEstimated
		}, 0.002, domain.UsageTurnCosts{Conflicts: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := twoCallReceipt()
			part := 0.001
			r.Calls[0].CostUSD = &part
			r.Calls[0].CostBasis = domain.UsageEstimated
			tc.change(&r)
			got := recordTurn(t, r, domain.UsageQuery{}).Totals
			if got.ActualUSD != 0 || got.EstimatedUSD != part+tc.existing || got.TurnCosts != tc.coverage {
				t.Fatalf("unexpected turn cost: %+v", got)
			}
		})
	}
}

func TestDirectChatTurnCostGroups(t *testing.T) {
	r := twoCallReceipt()
	r.UsageSource = domain.UsageSource{RunID: "run", DirectChatID: "chat", BotID: "bot", AccountID: "host:test", SessionID: "session"}
	report := recordTurn(t, r, domain.UsageQuery{})
	if report.Totals.Calls != 2 || report.Totals.EstimatedUSD != .004 || len(report.Items) != 2 || report.Items[0].DirectChatID != "chat" || report.Items[0].BotID != "bot" {
		t.Fatalf("私聊费用或来源丢失 %+v", report)
	}
	for _, group := range []string{"project", "channel", "member", "task"} {
		if len(report.Rankings[group]) != 0 {
			t.Fatalf("私聊计入了无关的 %s", group)
		}
	}
	for _, group := range []string{"session", "account", "model"} {
		if len(report.Rankings[group]) != 1 || report.Rankings[group][0].UsageTotals != report.Totals {
			t.Fatalf("私聊未完整计入 %s", group)
		}
	}
	r.ProjectID = "project"
	bound := recordTurn(t, r, domain.UsageQuery{})
	if groups := bound.Rankings["project"]; len(groups) != 1 || groups[0].ID != "project" || groups[0].UsageTotals != report.Totals {
		t.Fatal("绑定项目未获得本次私聊用量")
	}
}
