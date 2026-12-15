package provider

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func usageReportForReceipt(t *testing.T, receipt domain.ExecutionReceipt) domain.UsageReport {
	t.Helper()
	ledger, err := usage.NewLedger(domain.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	source := domain.UsageReceipt{ID: "turn", UsageSource: domain.UsageSource{RunID: "turn"}, Time: time.Now(),
		Calls: receipt.UsageCalls, Usage: receipt.Usage, Accounting: receipt.Accounting}
	ledger.Record(source)
	report := ledger.Report()
	var trace domain.UsageTotals
	calls := 0
	run := usage.SummarizeRun(source, &trace, func(domain.UsageCall) { calls++ })
	if run != report.Totals || trace != report.Totals || calls != run.Calls {
		t.Fatalf("trace usage = %+v, calls = %d, ledger = %+v", trace, calls, report.Totals)
	}
	return report
}

func TestACPEndTurnUsage(t *testing.T) {
	for _, mode := range []string{"context-end-turn-usage", "end-turn-usage", "end-turn-invalid-sum", "end-turn-child-usage", "end-turn-overflow"} {
		t.Run(mode, func(t *testing.T) {
			p, req := genericFixture(t, "acp", mode)
			req.ContextGeneration = "generation"
			got, err := p.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil })
			if err != nil || got.State != domain.RunSucceeded || got.Text != "hello world" {
				t.Fatalf("ACP receipt = %+v, err = %v", got, err)
			}
			report := usageReportForReceipt(t, got)
			switch mode {
			case "context-end-turn-usage":
				if got.ContextWindow == nil || got.ContextWindow.LatestTokens == nil || *got.ContextWindow.LatestTokens != 80 {
					t.Fatalf("current window = %+v", got.ContextWindow)
				}
				if report.Totals != (domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 99, Output: 15, CacheRead: 4, CacheWrite: 2}, Aggregates: 1, UnknownCosts: 1}) {
					t.Fatalf("usage included context or session cost: %+v", report.Totals)
				}
			case "end-turn-usage":
				if report.Totals != (domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 99, Output: 15, CacheRead: 6}, Aggregates: 1, UnknownCosts: 1, UnknownCacheWrites: 1}) {
					t.Fatalf("expected one aggregate with unreported cache writes: %+v", report.Totals)
				}
			default:
				if got.Usage != nil || got.Accounting != nil || len(report.Items) != 0 {
					t.Fatalf("unverified prompt usage = %+v", report.Items)
				}
			}
		})
	}
}
