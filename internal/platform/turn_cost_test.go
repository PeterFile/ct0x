package platform_test

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorkspaceTurnCostHTTP(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "计费测试", domain.Permanent)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r, err := noNativeFixture(ctx, req, emit)
		if err != nil {
			return r, err
		}
		at := time.Date(2026, 10, 12, 23, 59, 59, 0, time.Local)
		first := 0.125
		r.UsageCalls = []domain.UsageCall{
			{Time: at, Model: "first", UsageTokens: domain.UsageTokens{Input: 17, Output: 5}, CostUSD: &first, CostBasis: domain.UsageEstimated},
			{Time: at.Add(time.Second), Model: "second", UsageTokens: domain.UsageTokens{Input: 21, Output: 9}},
		}
		r.Usage = &domain.Usage{InputTokens: 38, OutputTokens: 14}
		r.Accounting = &domain.InferenceAccounting{Usage: r.Usage, Complete: true, Cost: &domain.MonetaryCost{Amount: "0.5", Currency: "USD", Basis: domain.CostCLIEstimate}}
		return r, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "核对整轮费用", RecipientMemberIDs: []domain.ID{member.ID}}
	m := f.message(t, in, key("turn-cost"))
	f.message(t, in, key("turn-cost"))
	nextRun(t, f.p)
	run := waitForContextRun(t, f, f.scope, member.ID, m.Message.ID)
	server := libraryAPI(t, f)
	usage := func(q string) domain.UsageReport {
		t.Helper()
		return libraryResponse[domain.UsageReport](t, libraryRequest(t, server, http.MethodGet, "/api/v1/me/usage?run_id="+string(run.ID)+q, "", "", nil), http.StatusOK)
	}
	page := usage("&limit=1")
	total := page.Totals
	if total.Input != 38 || total.Output != 14 || total.Calls != 2 || total.Aggregates != 0 || total.EstimatedUSD != 0.5 || total.UnknownCosts != 1 ||
		total.TurnCosts != (domain.UsageTurnCosts{Applied: 1, EstimatedUSD: 0.375}) || len(page.Items) != 1 || page.Items[0].Model != "second" || page.Items[0].CostUSD != nil || page.NextCursor == "" {
		t.Fatalf("first page = %+v", page)
	}
	next := usage("&limit=1&before=" + page.NextCursor)
	if next.Totals != total || len(next.Items) != 1 || next.Items[0].Model != "first" || next.Items[0].CostUSD == nil || *next.Items[0].CostUSD != 0.125 || next.NextCursor != "" {
		t.Fatalf("second page = %+v", next)
	}
	day := usage("&to=2026-10-12")
	if day.Totals.EstimatedUSD != 0.125 || day.Totals.TurnCosts != (domain.UsageTurnCosts{Partial: 1}) || day.Totals != usage("&model=first").Totals || len(page.Days) != 2 || page.Days[0].UsageTotals != day.Totals {
		t.Fatalf("partial totals = %+v", day.Totals)
	}
	model := usage("&model=second")
	if model.Totals.EstimatedUSD != 0 || model.Totals.UnknownCosts != 1 || model.Totals.TurnCosts != (domain.UsageTurnCosts{Partial: 1}) ||
		len(page.Rankings["model"]) != 2 || page.Rankings["model"][0].UsageTotals != model.Totals || page.Rankings["session"][0].UsageTotals != total {
		t.Fatalf("ranking = %+v", page.Rankings)
	}
	trace := libraryResponse[domain.RunTrace](t, libraryRequest(t, server, http.MethodGet, "/api/v1/me/agent-runs/"+string(run.ID)+"/trace", "", "", nil), http.StatusOK)
	if trace.Stats.Usage != total || len(trace.Runs) != 1 || trace.Runs[0].Stats.Usage != total || len(trace.Runs[0].UsageCalls) != 2 || trace.Runs[0].UsageCalls[1].CostUSD != nil {
		t.Fatalf("trace mismatch = %+v", trace)
	}
	if os.Getenv("AW_RUN_TURN_COST_E2E") == "1" {
		verifyUsageBrowser(t, f, "turn-cost", os.Getenv("AW_TURN_COST_EVIDENCE"))
	}
}
