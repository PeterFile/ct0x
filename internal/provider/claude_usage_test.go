package provider

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func readClaudeUsage(t *testing.T, frames []string, resume string) claudeTurnResult {
	t.Helper()
	w, _ := claudeTestPipeWire(t, append([]string{`{"type":"system","subtype":"init","session_id":"test-claude"}`}, frames...))
	conn := claudeConnection{w: w}
	result, err := conn.runTurn(domain.RunRequest{Prompt: "核对用量", NativeSessionID: resume, ClaimToken: "sensitive-claim", MCPToken: "sensitive-mcp"})
	if err != nil || result.state != domain.RunSucceeded || result.text != "完成" {
		t.Fatalf("Claude turn state=%s text=%q err=%v", result.state, result.text, err)
	}
	return result
}

const (
	claudeStart   = `{"type":"stream_event","session_id":"test-claude","event":{"type":"message_start","message":{"id":"private-1","model":"model-a","usage":{"input_tokens":10,"cache_read_input_tokens":6,"cache_creation_input_tokens":2,"output_tokens":1}}}}`
	claudeDelta   = `{"type":"stream_event","session_id":"test-claude","event":{"type":"message_delta","usage":{"output_tokens":7}}}`
	claudeStop    = `{"type":"stream_event","session_id":"test-claude","event":{"type":"message_stop"}}`
	claudeSummary = `{"type":"result","subtype":"success","session_id":"test-claude","result":"完成","total_cost_usd":0.004,"usage":{"input_tokens":10,"cache_read_input_tokens":6,"cache_creation_input_tokens":2,"output_tokens":7},"modelUsage":{"model-a":{"inputTokens":10,"cacheReadInputTokens":6,"cacheCreationInputTokens":2,"outputTokens":7,"costUSD":0.004}}}`
)

func TestClaudeUsageLedger(t *testing.T) {
	first := `{"type":"assistant","session_id":"test-claude","message":{"id":"private-1","model":"model-a","content":[{"type":"text","text":"正在"}],"usage":{"input_tokens":10,"cache_read_input_tokens":6,"cache_creation_input_tokens":2,"output_tokens":1}}}`
	second := strings.ReplaceAll(claudeStart, "private-1", "private-2")
	second = strings.ReplaceAll(second, "model-a", "model-b")
	result := readClaudeUsage(t, []string{
		claudeStart, first, strings.Replace(first, "正在", "查询", 1), strings.Replace(claudeDelta, ":7", ":3", 1), claudeDelta, claudeDelta, claudeStop,
		claudeStart, claudeDelta, claudeStop,
		second, claudeDelta, claudeStop,
		`{"type":"result","subtype":"success","session_id":"test-claude","result":"完成","total_cost_usd":0.012,"usage":{"input_tokens":20,"cache_read_input_tokens":12,"cache_creation_input_tokens":4,"output_tokens":14},"modelUsage":{"model-a":{"inputTokens":10,"outputTokens":7,"cacheReadInputTokens":6,"cacheCreationInputTokens":2,"costUSD":0.004},"model-b":{"inputTokens":10,"outputTokens":7,"cacheReadInputTokens":6,"cacheCreationInputTokens":2,"costUSD":0.008}}}`,
	}, "")
	if result.usage == nil || *result.usage != (domain.Usage{InputTokens: 36, OutputTokens: 14, CacheReadTokens: 12}) || len(result.calls) != 2 || result.accounting == nil || !result.accounting.Complete || result.accounting.Cost == nil || result.accounting.Cost.Amount != "0.012" || result.accounting.Cost.Basis != domain.CostCLIEstimate {
		t.Fatalf("usage=%+v calls=%+v accounting=%+v", result.usage, result.calls, result.accounting)
	}
	receipt := domain.ExecutionReceipt{Usage: result.usage, UsageCalls: result.calls, Accounting: result.accounting}
	raw, err := json.Marshal(receipt)
	if err != nil || strings.Contains(string(raw), "private-") {
		t.Fatalf("native ID persisted: %v", err)
	}
	ledger, err := usage.NewLedger(domain.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	ledger.Record(domain.UsageReceipt{ID: "workspace-turn", Time: time.Now(), Usage: receipt.Usage, Calls: receipt.UsageCalls, Accounting: receipt.Accounting})
	report := ledger.Report()
	if len(report.Items) != 2 || len(report.Rankings["model"]) != 2 || report.Totals != (domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 20, Output: 14, CacheRead: 12, CacheWrite: 4}, Calls: 2, EstimatedCosts: 2, EstimatedUSD: 0.012}) {
		t.Fatalf("ledger=%+v", report)
	}
	for i, model := range []string{"model-a", "model-b"} {
		call := result.calls[i]
		if call.Model != model || call.Time.IsZero() || call.CostUSD == nil || *call.CostUSD != float64(i+1)*0.004 || call.CostBasis != domain.UsageEstimated {
			t.Fatalf("call=%+v", call)
		}
	}
}

func TestClaudeUsageRequiresCompleteCurrentEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream []string
	}{
		{"missing", nil},
		{"missing stop", []string{claudeStart, claudeDelta}},
		{"only placeholder", []string{strings.Replace(claudeStart, ":1}", ":7}", 1), claudeStop}},
		{"missing cache", []string{strings.Replace(claudeStart, `"cache_creation_input_tokens":2,`, "", 1), claudeDelta, claudeStop}},
		{"different session", []string{strings.Replace(claudeStart, "test-claude", "other", 1), claudeDelta, claudeStop}},
		{"nested", []string{strings.Replace(claudeStart, `"event":`, `"parent_tool_use_id":"child","event":`, 1), claudeDelta, claudeStop}},
		{"claim", []string{strings.Replace(claudeStart, "model-a", "sensitive-claim", 1), claudeDelta, claudeStop}},
		{"credential", []string{strings.Replace(claudeStart, "model-a", "sensitive-mcp", 1), claudeDelta, claudeStop}},
		{"mismatch", []string{claudeStart, strings.Replace(claudeDelta, ":7", ":42", 1), claudeStop}},
		{"negative", []string{claudeStart, strings.Replace(claudeDelta, ":7", ":-1", 1), claudeStop}},
		{"bad stream", []string{claudeStart, strings.Replace(claudeDelta, ":7", `:"unknown"`, 1), claudeStop}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := readClaudeUsage(t, append(tc.stream, claudeSummary), "")
			if len(res.calls) != 0 || res.usage == nil || res.accounting == nil || res.accounting.CacheWriteTokens == nil || *res.accounting.CacheWriteTokens != 2 || res.accounting.Cost == nil || res.accounting.Cost.Basis != domain.CostCLIEstimate {
				t.Fatalf("calls=%+v usage=%+v accounting=%+v", res.calls, res.usage, res.accounting)
			}
			ledger, _ := usage.NewLedger(domain.UsageQuery{})
			ledger.Record(domain.UsageReceipt{ID: "workspace-turn", UsageSource: domain.UsageSource{RunID: "run"}, Time: time.Now(), Usage: res.usage, Calls: res.calls, Accounting: res.accounting})
			report := ledger.Report()
			if len(report.Items) != 1 || report.Items[0].Kind != "turn" || report.Totals != (domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 10, Output: 7, CacheRead: 6, CacheWrite: 2}, Aggregates: 1, EstimatedCosts: 1, EstimatedUSD: 0.004}) {
				t.Fatalf("report=%+v", report)
			}
		})
	}
}

func TestClaudeUsageWithPriorSession(t *testing.T) {
	res := readClaudeUsage(t, []string{claudeStart, claudeDelta, claudeStop, strings.Replace(claudeSummary, `"inputTokens":10`, `"inputTokens":12345`, 1)}, "test-claude")
	if res.usage == nil || res.usage.InputTokens != 18 || len(res.calls) != 1 || res.calls[0].CostUSD != nil || res.calls[0].CostBasis != domain.UsageUnknown || res.accounting == nil || res.accounting.Cost != nil {
		t.Fatalf("restored spend counted: %+v", res)
	}
}

func TestClaudeUsageAggregateSources(t *testing.T) {
	raw := `{"type":"result","subtype":"success","session_id":"test-claude","result":"完成","modelUsage":{"model-a":{"inputTokens":11,"cacheReadInputTokens":7,"cacheCreationInputTokens":3,"outputTokens":9,"costUSD":0.05}},"total_cost_usd":0.05}`
	models := readClaudeUsage(t, []string{raw}, "")
	if len(models.calls) != 0 || models.usage == nil || *models.usage != (domain.Usage{InputTokens: 21, CacheReadTokens: 7, OutputTokens: 9}) || models.accounting == nil || models.accounting.CacheWriteTokens == nil || *models.accounting.CacheWriteTokens != 3 || models.accounting.Cost == nil || models.accounting.Cost.Amount != "0.05" {
		t.Fatalf("model totals = %+v", models)
	}
	restored := readClaudeUsage(t, []string{raw}, "test-claude")
	if restored.usage != nil || restored.accounting != nil || len(restored.calls) != 0 {
		t.Fatalf("restored totals leaked into current turn: %+v", restored)
	}
	incomplete := readClaudeUsage(t, []string{strings.Replace(raw, `"cacheCreationInputTokens":3,`, "", 1)}, "")
	if incomplete.accounting == nil || incomplete.accounting.CacheWriteTokens != nil {
		t.Fatalf("missing cache write treated as zero: %+v", incomplete)
	}
}

func TestClaudeUsageWholeEstimateStaysOnTurn(t *testing.T) {
	second := strings.Replace(claudeStart, "private-1", "private-2", 1)
	res := readClaudeUsage(t, []string{claudeStart, claudeDelta, claudeStop, second, claudeDelta, claudeStop,
		`{"type":"result","subtype":"success","session_id":"test-claude","result":"完成","total_cost_usd":0.004,"usage":{"input_tokens":20,"cache_read_input_tokens":12,"cache_creation_input_tokens":4,"output_tokens":14},"modelUsage":{"model-a":{"inputTokens":20,"cacheReadInputTokens":12,"cacheCreationInputTokens":4,"outputTokens":14,"costUSD":0.004}}}`,
	}, "")
	if len(res.calls) != 2 || res.accounting == nil || res.accounting.Cost == nil || res.accounting.Cost.Amount != "0.004" || res.accounting.Cost.Basis != domain.CostCLIEstimate {
		t.Fatalf("missing whole estimate: %+v", res)
	}
	for _, call := range res.calls {
		if call.CostUSD != nil || call.CostBasis != domain.UsageUnknown {
			t.Fatalf("whole estimate allocated to call: %+v", call)
		}
	}
	ledger, err := usage.NewLedger(domain.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	ledger.Record(domain.UsageReceipt{ID: "turn", Calls: res.calls, Usage: res.usage, Accounting: res.accounting})
	got := ledger.Report()
	if got.Totals.EstimatedUSD != 0.004 || got.Totals.TurnCosts.EstimatedUSD != 0.004 ||
		got.Totals.UnknownCosts != 2 || got.Totals.Calls != 2 || len(got.Items) != 2 {
		t.Fatalf("whole estimate not retained in usage: %+v", got)
	}
}

func TestClaudeUsageResultMustMatchSession(t *testing.T) {
	const init = `{"type":"system","subtype":"init","session_id":"test-claude"}`
	foreign := strings.Replace(claudeSummary, "test-claude", "unrelated", 1)
	for _, tc := range []struct {
		name, resume string
		frames       []string
	}{
		{"foreign", "", []string{init, claudeStart, claudeDelta, claudeStop, foreign}},
		{"nested", "", []string{init, strings.Replace(claudeSummary, `"type":`, `"parent_tool_use_id":"child","type":`, 1)}},
		{"cold resume", "test-claude", []string{foreign}},
		{"changed init", "", []string{init, strings.Replace(init, "test-claude", "unrelated", 1), foreign}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _ := claudeTestPipeWire(t, tc.frames)
			c := claudeConnection{w: w, accept: func(string) error { t.Fatal("unexpected acceptance"); return nil }}
			res, err := c.runTurn(domain.RunRequest{Prompt: "核对", NativeSessionID: tc.resume})
			if !errors.Is(err, protocolError) || res.accepted || res.text != "" || res.usage != nil || res.accounting != nil || len(res.calls) != 0 || c.sessionID == "unrelated" {
				t.Fatalf("unrelated result accepted: %+v err=%v", res, err)
			}
		})
	}
}
