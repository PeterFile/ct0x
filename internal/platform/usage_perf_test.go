package platform_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestUsageReadComparison(t *testing.T) {
	mode := os.Getenv("AW_USAGE_COMPARISON")
	if mode == "" {
		t.Skip("set AW_USAGE_COMPARISON=both to benchmark the two usage reads")
	}
	f := newFixture(t)
	member := f.member(t, "用量核验", domain.Permanent)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		receipt, err := noNativeFixture(ctx, req, emit)
		at := time.Date(2024, 2, 25, 12, 0, 0, 0, time.Local)
		amount := 0.125
		for i := range 64 {
			receipt.UsageCalls = append(receipt.UsageCalls, domain.UsageCall{
				Time: at.AddDate(0, 0, i%7), Model: fmt.Sprintf("sample-%d", i%4),
				UsageTokens: domain.UsageTokens{Input: 80, Output: 21, CacheRead: 4, CacheWrite: 8},
				CostBasis:   domain.UsageActual, CostUSD: &amount,
			})
		}
		receipt.Usage = &domain.Usage{InputTokens: 92 * 64, OutputTokens: 21 * 64, CacheReadTokens: 4 * 64}
		return receipt, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i := range 16 {
		text := fmt.Sprintf("核对本周用量 %d", i)
		message := f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key(text))
		nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, member.ID, message.Message.ID)
	}
	server := libraryAPI(t, f)
	for range 5 {
		for _, query := range []string{"limit=20", "summary=model&timezone=UTC"} {
			if mode == "before" && query != "limit=20" {
				continue
			}
			path := "/api/v1/me/usage?from=2024-02-25&to=2024-03-02&" + query
			response := libraryRequest(t, server, http.MethodGet, path, "", "", nil)
			size := response.Body.Len()
			report := libraryResponse[domain.UsageReport](t, response, http.StatusOK)
			if report.Totals.Calls != 1024 || report.Totals.Input != 81920 || report.Totals.ActualUSD != 128 ||
				len(report.Days) != 7 || report.Days[4].Input != 11520 || len(report.Rankings["model"]) != 4 {
				t.Fatalf("invalid usage for %s: %+v", query, report.Totals)
			}
			result := testing.Benchmark(func(b *testing.B) {
				for b.Loop() {
					out := libraryRequest(t, server, http.MethodGet, path, "", "", nil)
					if out.Code != http.StatusOK || out.Body.Len() != size {
						b.Fatalf("HTTP %d, %d bytes, expected %d", out.Code, out.Body.Len(), size)
					}
				}
			})
			t.Logf("%s response=%d B %s %s", query, size, result.String(), result.MemString())
		}
	}
}
