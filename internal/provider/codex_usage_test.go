package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func codexUsageReceipt(t *testing.T, resumed bool, turns ...[]string) domain.ExecutionReceipt {
	t.Helper()
	reader, input, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer input.Close()
	w := &wire{ctx: t.Context(), input: input, incoming: make(chan json.RawMessage, 5+len(turns[0]))}
	w.incoming <- json.RawMessage(`{"id":1,"result":{"userAgent":"usage-fixture"}}`)
	w.incoming <- json.RawMessage(`{"id":2,"result":{"model":"observed","thread":{"id":"thread","ephemeral":false,"status":{"type":"idle"}}}}`)
	req := domain.RunRequest{Prompt: "统计用量", Model: "configured"}
	if resumed {
		req.NativeSessionID = "thread"
		w.incoming <- json.RawMessage(strings.Replace(codexUsageOne, "current", "prior", 1))
	}
	protocol := codexProtocol{w: w}
	var receipt domain.ExecutionReceipt
	for i, events := range turns {
		id := fmt.Sprintf("turn-%d", i)
		if i > 0 {
			w.incoming = make(chan json.RawMessage, len(events)+2)
			req.NativeSessionID = receipt.NativeSessionID
		}
		w.incoming <- json.RawMessage(fmt.Sprintf(`{"id":%d,"result":{"turn":{"id":"%s","status":"inProgress"}}}`, 3+i, id))
		for _, event := range events {
			w.incoming <- json.RawMessage(strings.ReplaceAll(event, "current", id))
		}
		w.incoming <- json.RawMessage(fmt.Sprintf(`{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"%s","status":"completed","items":[{"id":"answer","type":"agentMessage","text":"完成"}]}}}`, id))
		close(w.incoming)
		receipt = domain.ExecutionReceipt{}
		if err := runCodex(&protocol, req, &receipt, nil, false, i > 0); err != nil || receipt.State != domain.RunSucceeded {
			t.Fatalf("turn %d receipt state=%s, err=%v", i, receipt.State, err)
		}
	}
	return receipt
}

const (
	codexUsageSingle = `{"inputTokens":100,"cachedInputTokens":70,"cacheWriteInputTokens":10,"outputTokens":12,"reasoningOutputTokens":3,"totalTokens":112}`
	codexUsageDouble = `{"inputTokens":200,"cachedInputTokens":140,"cacheWriteInputTokens":20,"outputTokens":24,"reasoningOutputTokens":6,"totalTokens":224}`
	codexUsagePrefix = `{"method":"thread/tokenUsage/updated","params":{"threadId":"thread","turnId":"current","tokenUsage":{"last":` + codexUsageSingle + `,"total":`
	codexUsageOne    = codexUsagePrefix + codexUsageSingle + `}}}`
	codexUsageTwo    = codexUsagePrefix + codexUsageDouble + `}}}`
	codexRawOne      = `{"method":"rawResponse/completed","params":{"threadId":"thread","turnId":"current","responseId":"private-response-1","usageMetadata":{"amount":"1.23"},"usage":` + codexUsageSingle + `}}`
)

func TestCodexUsageLedger(t *testing.T) {
	rawTwo := strings.Replace(codexRawOne, "response-1", "response-2", 1)
	foreign := strings.Replace(codexUsageTwo, "current", "prior", 1)
	for _, tc := range []struct {
		name    string
		resumed bool
		events  []string
		calls   int
	}{
		{"raw_and_cumulative", false, []string{codexRawOne, codexRawOne, codexUsageOne, rawTwo, codexUsageTwo, codexUsageTwo}, 2},
		{"matching_counts", false, []string{codexUsageOne, codexUsageOne, codexUsageTwo, codexUsageOne}, 2},
		{"write_reported_only_in_update", false, []string{strings.Replace(codexRawOne, `"cacheWriteInputTokens":10,`, "", 1), codexUsageOne}, 1},
		{"missing_raw_usage", false, []string{strings.Replace(codexRawOne, codexUsageSingle, "null", 1), codexUsageOne}, 1},
		{"resumed", true, []string{codexUsageTwo, foreign}, 1},
		{"other_session", false, []string{strings.Replace(codexUsageTwo, `"thread"`, `"elsewhere"`, 1), foreign, codexUsageOne}, 1},
		{"raw_only", false, []string{codexRawOne, rawTwo, codexRawOne}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := codexUsageReceipt(t, tc.resumed, tc.events)
			if len(r.UsageCalls) != tc.calls || r.FirstCallUsage == nil || *r.FirstCallUsage != (domain.Usage{InputTokens: 100, CacheReadTokens: 70, OutputTokens: 12}) {
				t.Fatalf("first=%+v calls=%+v", r.FirstCallUsage, r.UsageCalls)
			}
			for _, call := range r.UsageCalls {
				if call.Model != "observed" || call.Time.IsZero() || call.Time.After(time.Now()) || call.CostBasis != domain.UsageUnknown || call.CostUSD != nil ||
					call.UsageTokens != (domain.UsageTokens{Input: 20, CacheRead: 70, CacheWrite: 10, Output: 12}) {
					t.Fatalf("call=%+v", call)
				}
			}
			if tc.name != "raw_only" && (r.Usage == nil || r.Usage.InputTokens != int64(100*tc.calls) || r.Usage.OutputTokens != int64(12*tc.calls)) {
				t.Fatalf("turn=%+v", r.Usage)
			}
			if data, err := json.Marshal(r); err != nil || strings.Contains(string(data), "private-response") {
				t.Fatalf("response ID escaped: %v", err)
			}
		})
	}
}

func TestCodexUsageFirstCall(t *testing.T) {
	first := strings.ReplaceAll(codexUsageOne, `"cachedInputTokens":70`, `"cachedInputTokens":10`)
	second := strings.Replace(codexUsageTwo, `"cachedInputTokens":140`, `"cachedInputTokens":80`, 1)
	reroute := `{"method":"model/rerouted","params":{"threadId":"thread","turnId":"current","toModel":"other"}}`
	for _, tc := range []struct {
		name   string
		events []string
		calls  int
	}{
		{"late_raw", []string{first, codexRawOne, second}, 2},
		{"rerouted", []string{first, reroute, codexRawOne, second}, 0},
		{"partial_updates", []string{first, codexRawOne, strings.Replace(second, codexUsageSingle, "null", 1)}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := codexUsageReceipt(t, false, tc.events)
			if r.FirstCallUsage == nil || *r.FirstCallUsage != (domain.Usage{InputTokens: 100, CacheReadTokens: 10, OutputTokens: 12}) ||
				r.Usage == nil || r.Usage.CacheReadTokens != 80 || len(r.UsageCalls) != tc.calls {
				t.Fatalf("first=%+v total=%+v calls=%+v", r.FirstCallUsage, r.Usage, r.UsageCalls)
			}
		})
	}
}

func TestCodexUsageWarmTurn(t *testing.T) {
	r := codexUsageReceipt(t, false, []string{codexUsageOne}, []string{codexUsageTwo})
	if len(r.UsageCalls) != 1 || r.UsageCalls[0].CacheWrite != 10 || r.Usage == nil || r.Usage.InputTokens != 100 {
		t.Fatalf("warm turn counted previous usage: %+v, %+v", r.UsageCalls, r.Usage)
	}
	r = codexUsageReceipt(t, false, []string{codexUsageOne}, []string{codexRawOne}, []string{codexUsageTwo})
	if len(r.UsageCalls) != 0 || r.Usage != nil {
		t.Fatalf("reused a stale baseline after missing totals: %+v, %+v", r.UsageCalls, r.Usage)
	}
	r = codexUsageReceipt(t, false, []string{codexRawOne}, []string{codexUsageOne, codexRawOne, codexUsageTwo})
	if r.FirstCallUsage != nil || len(r.UsageCalls) != 0 || r.Usage != nil {
		t.Fatalf("reported a partial turn without a baseline: %+v", r)
	}
	r = codexUsageReceipt(t, false, []string{codexRawOne}, []string{codexRawOne, codexUsageTwo})
	if r.FirstCallUsage == nil || r.FirstCallUsage.CacheReadTokens != 70 || len(r.UsageCalls) != 1 || r.Usage != nil {
		t.Fatalf("raw usage without a baseline: %+v", r)
	}
}

func TestCodexUsageReportFallback(t *testing.T) {
	reroute := `{"method":"model/rerouted","params":{"threadId":"thread","turnId":"current","toModel":"other"}}`
	aggregate := domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 40, CacheRead: 140, CacheWrite: 20, Output: 24}, Aggregates: 1, UnknownCosts: 1}
	withoutWrite := strings.ReplaceAll(codexUsageOne, `"cacheWriteInputTokens":10,`, "")
	for _, tc := range []struct {
		name   string
		events []string
		want   domain.UsageTotals
	}{
		{"cache_write_missing", []string{withoutWrite}, domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 30, CacheRead: 70, Output: 12}, Calls: 1, UnknownCosts: 1, UnknownCacheWrites: 1}},
		{"gap", []string{codexUsageTwo}, aggregate},
		{"rerouted", []string{codexUsageOne, reroute, codexUsageTwo}, aggregate},
		{"partial_last", []string{codexUsageOne, strings.Replace(codexUsageTwo, `"outputTokens":12,`, "", 1)}, aggregate},
		{"invalid_cache", []string{strings.ReplaceAll(codexUsageOne, `"cacheWriteInputTokens":10`, `"cacheWriteInputTokens":31`)}, domain.UsageTotals{UsageTokens: domain.UsageTokens{Input: 30, CacheRead: 70, Output: 12}, Aggregates: 1, UnknownCosts: 1, UnknownCacheWrites: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := codexUsageReceipt(t, false, tc.events)
			l, err := usage.NewLedger(domain.UsageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			l.Record(domain.UsageReceipt{ID: "receipt", UsageSource: domain.UsageSource{RunID: "turn"}, Time: time.Now(), Calls: r.UsageCalls, Usage: r.Usage, Accounting: r.Accounting})
			report := l.Report()
			if report.Totals != tc.want || len(report.Items) != 1 {
				t.Fatalf("report=%+v, want %+v", report.Totals, tc.want)
			}
			data, err := json.Marshal(report.Items[0])
			if err != nil || strings.Contains(string(data), `"cache_write_unknown":true`) != (tc.want.UnknownCacheWrites == 1) {
				t.Fatalf("cache write state=%s err=%v", data, err)
			}
		})
	}
}
