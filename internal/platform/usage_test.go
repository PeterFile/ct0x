package platform_test

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestWorkspaceUsageHTTP(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "小雨", domain.Permanent)
	server := libraryAPI(t, f)
	read := func(query string) domain.UsageReport {
		t.Helper()
		w := libraryRequest(t, server, http.MethodGet, "/api/v1/me/usage"+query, "", "", nil)
		if strings.Contains(w.Body.String(), "私有标识") || strings.Contains(w.Body.String(), "私有内容") {
			t.Fatal("用量接口泄漏了内容或原生标识")
		}
		return libraryResponse[domain.UsageReport](t, w, http.StatusOK)
	}
	if got := read(""); len(got.Items) != 0 || got.Totals != (domain.UsageTotals{}) {
		t.Fatalf("empty workspace = %+v", got)
	}
	for _, query := range []string{"?account_id=", "?from=bad", "?from=2026-09-10&to=2026-09-01", "?before=nope", "?channel_id=missing-project", "?limit=250", "?from=2026-09-10&from=2026-09-11"} {
		if w := libraryRequest(t, server, "GET", "/api/v1/me/usage"+query, "", "", nil); w.Code != http.StatusBadRequest {
			t.Fatalf("%s returned %d", query, w.Code)
		}
	}
	date := time.Date(2026, 10, 12, 23, 59, 59, 0, time.Local)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at, estimated, subscription := time.Now().UTC(), 0.05, 0.01
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		return domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at,
			NativeSessionID: "native", Text: "私有内容", FirstCallUsage: &domain.Usage{InputTokens: 11}, Usage: &domain.Usage{InputTokens: 35, OutputTokens: 8},
			Accounting: &domain.InferenceAccounting{ResponseIDs: []string{"私有标识"}},
			UsageCalls: []domain.UsageCall{
				{Time: date, Model: "vendor/model-a", UsageTokens: domain.UsageTokens{Input: 4, CacheRead: 5, CacheWrite: 2, Output: 4}, CostBasis: domain.UsageEstimated, CostUSD: &estimated},
				{Time: date.Add(time.Second), Model: "model-b", UsageTokens: domain.UsageTokens{Input: 20, CacheRead: 3, CacheWrite: 1, Output: 4}, CostBasis: domain.UsageSubscription, CostUSD: &subscription},
			}}, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "请检查用量", RecipientMemberIDs: []domain.ID{member.ID}}
	m := f.message(t, in, key("usage"))
	f.message(t, in, key("usage"))
	nextRun(t, f.p)
	run := waitForContextRun(t, f, f.scope, member.ID, m.Message.ID)
	first := read("?limit=1&from=2026-10-11&to=2026-10-13")
	expected := domain.UsageTotals{Calls: 2, UsageTokens: domain.UsageTokens{Input: 24, CacheRead: 8, CacheWrite: 3, Output: 8}, EstimatedCosts: 1, SubscriptionCosts: 1, EstimatedUSD: 0.05, SubscriptionUSD: 0.01}
	if first.Totals != expected || len(first.Items) != 1 || first.NextCursor == "" || len(first.Days) != 3 ||
		first.Days[0].Calls != 0 || first.Days[1].Calls != 1 || first.Days[2].Calls != 1 {
		t.Fatalf("first page = %+v", first)
	}
	row := first.Items[0]
	if row.Kind != "call" || row.Model != "model-b" || row.MemberID != member.ID || row.MemberName != member.Name ||
		row.Scope != f.scope || row.SessionID != run.SessionID || row.RunID != run.ID || row.MessageID != m.Message.ID ||
		row.ReplyMessageID == "" || row.ReplyMessageID != run.ReplyMessageID || row.ProviderID != "test" {
		t.Fatalf("attribution = %+v", row)
	}
	next := read("?limit=1&before=" + first.NextCursor)
	if next.Totals != expected || len(next.Items) != 1 || next.Items[0].ID == row.ID || next.Items[0].Model != "vendor/model-a" || next.NextCursor != "" {
		t.Fatalf("second page = %+v", next)
	}
	for _, group := range []string{"project", "channel", "member", "account", "session"} {
		if shares := first.Rankings[group]; len(shares) != 1 || shares[0].UsageTotals != expected {
			t.Fatalf("ranking %s = %+v", group, shares)
		}
	}
	channel, session := first.Rankings["channel"][0], first.Rankings["session"][0]
	if channel.ProjectID != f.scope.ProjectID || channel.ProjectName != "测试" || session.MemberName != member.Name ||
		session.ChannelName != "群" || read("?project_id="+string(channel.ProjectID)+"&channel_id="+channel.ID).Totals != expected {
		t.Fatalf("ranking origin = %+v, %+v", channel, session)
	}
	if models := first.Rankings["model"]; len(models) != 2 || models[0].Name != "model-b" {
		t.Fatalf("model ranking = %+v", models)
	}
	query := "?project_id=" + string(f.scope.ProjectID) + "&channel_id=" + string(f.scope.ChannelID) + "&member_id=" + string(member.ID) + "&session_id=" + string(run.SessionID) + "&run_id=" + string(run.ID)
	if read(query).Totals != expected || read(query+"&model=vendor%2Fmodel-a").Totals.Input != 4 || read("?to=2026-10-12").Totals.Calls != 1 {
		t.Fatal("scope, model or date filter returned wrong totals")
	}
	for _, field := range []string{"account_id", "member_id", "task_id", "project_id", "session_id", "run_id", "model"} {
		if report := read("?" + field + "=other"); len(report.Items) != 0 || report.Totals.Calls != 0 {
			t.Fatalf("unrelated %s leaked rows", field)
		}
	}
	if row.AccountName != "本机配置" || row.AccountID != "host:test" || read("?account_id=host:test").Totals != expected {
		t.Fatalf("本机用量归属错误 %+v", row)
	}
	db, err := sql.Open("sqlite", f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("DELETE FROM turn_routes WHERE turn_id=?", run.ID); err != nil {
		t.Fatal(err)
	}
	trace, err := f.s.AgentRunTrace(f.ctx, run.ID)
	if err != nil || trace.Stats.Usage != expected {
		t.Fatalf("缺少账号绑定的历史执行仍应可追踪用量 %+v %v", trace.Stats.Usage, err)
	}
	history := read("?account_id=legacy:test")
	if history.Totals != expected || history.Items[0].AccountName != "历史未分类" || read("?account_id=host:test").Totals.Calls != 0 {
		t.Fatalf("历史记录归入了本机账号 %+v", history)
	}
}

func TestWorkspaceUsageTurnAndCompaction(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "压缩成员", domain.Permanent)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		receipt, err := noNativeFixture(ctx, req, emit)
		receipt.Usage = &domain.Usage{InputTokens: 321, CacheReadTokens: 300}
		receipt.FirstCallUsage = &domain.Usage{InputTokens: 123, CacheReadTokens: 100}
		return receipt, err
	}
	startStructuredFixture(t, &f, summaryGatewayFunc(fixtureSummary))
	_, req := postCompactionHistory(t, f, f.scope, member.ID, "历史记录", 20, true)
	if _, err := f.s.CompactSession(f.ctx, f.scope, req.SessionID, key("usage summary")); err != nil {
		t.Fatal(err)
	}
	replacement := successorSession(t, f, f.scope, req.SessionID)
	server := libraryAPI(t, f)
	read := func(id domain.ID) domain.UsageReport {
		return libraryResponse[domain.UsageReport](t, libraryRequest(t, server, "GET", "/api/v1/me/usage?session_id="+string(id), "", "", nil), http.StatusOK)
	}
	report := read(req.SessionID)
	if report.Totals.Calls != 0 || report.Totals.Aggregates != 2 || report.Totals.UnknownCosts != 2 || report.Totals.UnknownCacheWrites != 2 ||
		report.Totals.Input != 58 || report.Totals.CacheRead != 300 || report.Totals.Output != 11 ||
		len(report.Items) != 2 || report.Items[0].Kind != "compaction" || report.Items[0].Model != "fixture-small" || report.Items[1].Kind != "turn" {
		t.Fatalf("session usage = %+v", report)
	}
	missing := libraryResponse[domain.UsageReport](t, libraryRequest(t, server, "GET", "/api/v1/me/usage?model=", "", "", nil), http.StatusOK)
	if len(missing.Items) != 1 || missing.Items[0].Kind != "turn" || missing.Items[0].Model != "" {
		t.Fatalf("missing model filter = %+v", missing)
	}
	if got := read(replacement.ID); len(got.Items) != 0 {
		t.Fatalf("successor counted previous session again: %+v", got)
	}
}
