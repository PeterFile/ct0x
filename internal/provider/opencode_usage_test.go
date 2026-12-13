package provider

import (
	"encoding/json"
	"strings"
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

func TestOpenCodeStepUsage(t *testing.T) {
	first := `{"type":"step_finish","sessionID":"ses_1","part":{"id":"private_part_1","sessionID":"ses_1","reason":"tool-calls","cost":0.125,"tokens":{"input":33,"output":2,"reasoning":3,"cache":{"read":2,"write":0}}}}`
	second := `{"type":"step_finish","sessionID":"ses_1","part":{"id":"private_part_2","model":"local/second","reason":"stop","cost":0,"tokens":{"input":63,"output":4,"reasoning":6,"cache":{"read":4,"write":3}}}}`
	acc := openCodeEventAccumulator{defaultModel: "local/first", contextLimits: map[string]int64{"local/second": 16000}, generation: "generation"}
	for _, raw := range []string{
		`{"type":"step_start","sessionID":"ses_1"}`,
		first, strings.ReplaceAll(second, "ses_1", "foreign"), strings.Replace(first, "private_part_1", "private_part_3", 1),
		second, first,
		`{"type":"step_finish","sessionID":"ses_1","part":{"id":"bad","sessionID":"foreign","tokens":{"input":4,"output":2}}}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"id":"negative","tokens":{"input":-1,"output":8}}}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"id":"overflow","tokens":{"input":9223372036854775807,"output":1}}}`,
	} {
		if err := acc.apply(json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	var receipt domain.ExecutionReceipt
	acc.record(&receipt)
	if receipt.Usage == nil || *receipt.Usage != (domain.Usage{InputTokens: 140, OutputTokens: 20, CacheReadTokens: 8}) ||
		receipt.FirstCallUsage == nil || *receipt.FirstCallUsage != (domain.Usage{InputTokens: 35, OutputTokens: 5, CacheReadTokens: 2}) {
		t.Fatalf("usage = %+v, first call = %+v", receipt.Usage, receipt.FirstCallUsage)
	}
	if acc.contextWindow == nil || acc.contextWindow.LatestTokens == nil || *acc.contextWindow.LatestTokens != 70 {
		t.Fatalf("latest context = %+v", acc.contextWindow)
	}
	report := usageReportForReceipt(t, receipt)
	if report.Totals != (domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 129, Output: 20, CacheRead: 8, CacheWrite: 3},
		Calls: 3, EstimatedCosts: 2, EstimatedUSD: 0.25, UnknownCosts: 1}) {
		t.Fatalf("ledger = %+v", report.Totals)
	}
	if list := report.Rankings["model"]; len(list) != 2 {
		t.Fatalf("model totals = %+v", list)
	}
	raw, err := json.Marshal(receipt)
	if err != nil || strings.Contains(string(raw), "private_part") {
		t.Fatalf("native identifier leaked: %v", err)
	}
}

func TestOpenCodeIncompleteStepIdentityKeepsSingleTotal(t *testing.T) {
	var acc openCodeEventAccumulator
	for _, frame := range []string{
		`{"type":"step_finish","sessionID":"ses_1","part":{"id":"p1","tokens":{"input":7,"output":1,"cache":{"write":2}}}}`,
		`{"type":"step_start","sessionID":"ses_1"}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"tokens":{"input":8,"output":1,"cache":{"write":3}}}}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"tokens":{"input":8,"output":1,"cache":{"write":3}}}}`,
	} {
		if err := acc.apply(json.RawMessage(frame)); err != nil {
			t.Fatal(err)
		}
	}
	var receipt domain.ExecutionReceipt
	acc.record(&receipt)
	got := usageReportForReceipt(t, receipt)
	if got.Totals != (domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 15, Output: 2, CacheWrite: 5}, Aggregates: 1, UnknownCosts: 1}) {
		t.Fatalf("mixed identity = %+v", got.Totals)
	}
}

func TestOpenCodeStepMetadataStaysPrivate(t *testing.T) {
	acc := openCodeEventAccumulator{hasClaim: func(value string) bool { return strings.Contains(value, fixtureClaim) }}
	raw := `{"type":"step_finish","sessionID":"ses_1","part":{"id":"p1","cost":"unknown","model":"` + fixtureClaim + `","tokens":{"input":4,"output":2,"cache":{"write":0}}}}`
	if err := acc.apply(json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	var receipt domain.ExecutionReceipt
	acc.record(&receipt)
	report := usageReportForReceipt(t, receipt)
	if len(report.Items) != 1 || report.Items[0].Model != "" || report.Totals.UnknownCosts != 1 || report.Items[0].CostUSD != nil {
		t.Fatalf("untrusted metadata = %+v", report.Items)
	}
}
