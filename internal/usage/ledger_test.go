package usage_test

import (
	"fmt"
	"math"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func TestAggregateUsageCosts(t *testing.T) {
	ledger, err := usage.NewLedger(domain.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	write := int64(7)
	for i, cost := range []*domain.MonetaryCost{
		{Amount: "0.15", Currency: "USD", Basis: domain.CostProviderReported},
		{Amount: "0", Currency: "USD", Basis: domain.CostProviderReported},
		{Amount: "0.1", Currency: "USD", Basis: domain.CostRateEstimate},
		{Amount: "0.25", Currency: "USD", Basis: domain.CostSubscriptionEquivalent},
		{Amount: "0.5", Currency: "EUR", Basis: domain.CostProviderReported},
		{Amount: "NaN", Currency: "USD", Basis: domain.CostProviderReported},
		nil,
	} {
		ledger.Record(domain.UsageReceipt{ID: domain.ID(fmt.Sprint(i)), Model: "shared-model", Time: time.Now(),
			UsageSource: domain.UsageSource{RunID: "run", TaskID: "task", TaskTitle: "任务"},
			Accounting:  &domain.InferenceAccounting{Cost: cost, Usage: &domain.Usage{InputTokens: 27, CacheReadTokens: 10, OutputTokens: 5}, CacheWriteTokens: &write, Complete: true}})
	}
	report := ledger.Report()
	want := domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 70, Output: 35, CacheRead: 70, CacheWrite: 49}, Aggregates: 7, ActualCosts: 2, EstimatedCosts: 1, SubscriptionCosts: 1, ActualUSD: 0.15, EstimatedUSD: 0.1, SubscriptionUSD: 0.25, UnknownCosts: 3}
	if report.Totals != want || len(report.Rankings["task"]) != 1 || report.Rankings["task"][0].UsageTotals != want {
		t.Fatalf("usage or price = %+v", report)
	}
	if models := report.Rankings["model"]; len(models) != 1 || models[0].ID != "shared-model" || models[0].UsageTotals != want {
		t.Fatalf("cost sources for one model = %+v", models)
	}
}

func TestUsageCursorAndInvalidReceipts(t *testing.T) {
	q := domain.UsageQuery{PageQuery: domain.PageQuery{Limit: 3}}
	at := time.Now()
	seen := map[string]bool{}
	for range 4 {
		ledger, err := usage.NewLedger(q)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 11 {
			ledger.Record(domain.UsageReceipt{ID: domain.ID(fmt.Sprint(i)), Time: at, Usage: &domain.Usage{InputTokens: 10, CacheReadTokens: 3}})
		}
		for _, u := range []domain.Usage{{InputTokens: 1, CacheReadTokens: 2}, {InputTokens: 10, OutputTokens: -1}, {InputTokens: math.MaxInt64, OutputTokens: 1}} {
			ledger.Record(domain.UsageReceipt{Time: at, Usage: &u})
		}
		report := ledger.Report()
		if report.Totals.Input != 77 || report.Totals.CacheRead != 33 || report.Totals.Aggregates != 11 {
			t.Fatalf("totals changed across pages: %+v", report)
		}
		for _, r := range report.Items {
			if seen[r.ID] {
				t.Fatalf("repeated row %s", r.ID)
			}
			seen[r.ID] = true
		}
		q.Before = report.NextCursor
	}
	if len(seen) != 11 || q.Before != "" {
		t.Fatalf("rows = %d, cursor=%s", len(seen), q.Before)
	}
}
