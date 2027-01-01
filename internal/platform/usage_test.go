package platform_test

import (
	"context"
	"net/http"
	"slices"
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
	for _, query := range []string{
		"?summary=", "?summary=project", "?summary=model&limit=1", "?summary=agent&before=nope",
		"?summary=agent&model=a", "?summary=model&agent_id=member:test", "?summary=model&task_id=task", "?summary=model&provider_id=pi", "?provider_id=pi",
		"?summary=model&timezone=Unknown%2FZone", "?summary=agent&from=2026-03-10", "?agent_id=member:test",
		"?account_id=", "?from=bad", "?from=2026-09-10&to=2026-09-01", "?before=nope", "?channel_id=missing-project", "?limit=250", "?from=2026-09-10&from=2026-09-11",
	} {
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
	summary := libraryRequest(t, server, http.MethodGet, "/api/v1/me/usage?summary=model&from=2026-10-11&to=2026-10-13", "", "", nil)
	for _, field := range []string{"items", "next_cursor", "message_id", "session", "task", "channel", "project", "member", "run_id"} {
		if strings.Contains(summary.Body.String(), `"`+field+`"`) {
			t.Fatalf("摘要带入了 %s", field)
		}
	}
	report := libraryResponse[domain.UsageReport](t, summary, http.StatusOK)
	if report.Totals.CompletedTasks == nil || *report.Totals.CompletedTasks != 0 {
		t.Fatal("聊天不能计入已完成任务")
	}
	report.Totals.CompletedTasks = nil
	if !report.Totals.Incomplete || len(report.Days) != 3 || report.Days[0].Incomplete || !report.Days[1].Incomplete || !report.Days[2].Incomplete {
		t.Fatalf("未保留回执缺口 %+v", report)
	}
	report.Totals.Incomplete = false
	for i := range report.Days {
		report.Days[i].Incomplete = false
	}
	if report.Totals != expected || !slices.Equal(report.Days, first.Days) ||
		len(report.Rankings) != 2 || len(report.Rankings["model"]) != 2 ||
		report.Rankings["model"][0].UsageTotals != first.Rankings["model"][0].UsageTotals ||
		report.Rankings["model"][0].ProviderID != "test" || report.Rankings["model"][0].Model != "model-b" ||
		!slices.Equal(report.Rankings["account"], first.Rankings["account"]) {
		t.Fatalf("摘要与原账不符 %+v", report)
	}
	selected := read("?summary=model&account_id=host:test&model=model-b&provider_id=test")
	if selected.Totals.Input != 20 || selected.Totals.SubscriptionUSD != 0.01 || len(selected.Rankings["model"]) != 2 ||
		len(selected.Days) != 1 || selected.Days[0].Input != 20 {
		t.Fatalf("模型选择改变了基础分布或没有过滤趋势 %+v", selected)
	}
	agents := read("?summary=agent&member_id=" + string(member.ID))
	if len(agents.Rankings["member"]) != 1 || agents.Rankings["member"][0].Name != member.Name ||
		len(agents.Rankings["agent"]) != 1 || agents.Rankings["agent"][0].Name != member.Name ||
		agents.Rankings["agent"][0].Input != expected.Input || agents.Rankings["agent"][0].ID != "member:"+string(member.ID) {
		t.Fatalf("成员链接未保留身份 %+v", agents)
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
	db, err := f.openFixtureWriter()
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
	if _, err := db.Exec(`UPDATE turns SET receipt_json=json_set(receipt_json,'$.usage_calls[0].model',?,'$.usage_calls[1].model',?) WHERE id=?`,
		"https://invalid.test/私有标识", "sk-syntheticsecretfortest", run.ID); err != nil {
		t.Fatal(err)
	}
	private := read("?summary=model&model=")
	if private.Totals.Input != 24 || len(private.Rankings["model"]) != 1 || private.Rankings["model"][0].Name != "" ||
		strings.Contains(private.Rankings["model"][0].ID, "synthetic") {
		t.Fatalf("模型名没有隐藏或改变了原有统计值")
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

func TestUsageSummaryCombinesBotMembershipAndChats(t *testing.T) {
	f := newDirectFixture(t, true, nil)
	bot := f.documentBot(t, "用量助手")
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "测试"}, key("project"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "群"}, key("channel"))
	if err != nil {
		t.Fatal(err)
	}
	f.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	member, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{BotID: bot}, key("member"))
	if err != nil {
		t.Fatal(err)
	}
	direct := f.directChat(t, bot, "", "私聊")
	f.directSend(t, direct.ID, "私聊用量")
	nextRun(t, f.p)
	f.directState(t, direct.ID, domain.RunSucceeded)
	m := f.message(t, domain.MessageInput{Content: "群聊用量", RecipientMemberIDs: []domain.ID{member.ID}}, key("message"))
	nextRun(t, f.p)
	waitForContextRun(t, f, f.scope, member.ID, m.Message.ID)
	server := libraryAPI(t, f)
	read := func(query string) domain.UsageSummaryReport {
		return libraryResponse[domain.UsageSummaryReport](t, libraryRequest(t, server, http.MethodGet, "/api/v1/me/usage?summary=agent"+query, "", "", nil), http.StatusOK)
	}
	summary := read("&agent_id=bot:" + string(bot))
	agents := summary.Rankings["agent"]
	if len(agents) != 1 || agents[0].Name != "用量助手" || agents[0].ID != "bot:"+string(bot) || agents[0].Input != 200 || summary.Totals.Output != 40 || summary.Totals.Input != 200 ||
		agents[0].ProjectName != "" || agents[0].ChannelName != "" {
		t.Fatalf("私聊与成员没有归入同一 Bot %+v", summary)
	}
	old := read("&member_id=" + string(member.ID))
	if old.Totals.Input != 100 || old.Totals.Output != 20 || len(old.Rankings["member"]) != 1 || old.Rankings["member"][0].ID != string(member.ID) {
		t.Fatalf("旧成员链接改变了范围 %+v", old)
	}
}

func TestUsageSummaryCompletedTasks(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	question := consoleQuestion(t, f.fixture, owner.identity, f.task.ID, "需要哪种格式", "usage")
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	check := func(query string, want int) {
		t.Helper()
		got := libraryResponse[domain.UsageSummaryReport](t, f.request("GET", "/api/v1/me/usage?summary=agent&timezone=UTC"+query, "", "", ""), http.StatusOK)
		if got.Totals.CompletedTasks == nil || *got.Totals.CompletedTasks != want {
			t.Fatalf("%s 完成任务数=%v，期望 %d", query, got.Totals.CompletedTasks, want)
		}
	}
	check("", 0)
	if _, err := f.s.AnswerDecision(f.ctx, question.ID, domain.AnswerInput{Version: question.Version, Text: "CSV"}, key("answer")); err != nil {
		t.Fatal(err)
	}
	next := f.next(t)
	close(next.release)
	f.waitForSettled(t, next.identity.TurnID)
	expectCompletion(t, f, next.identity.AttemptID)
	task, err := f.s.Task(f.ctx, f.scope, f.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	day := task.CompletedAt.UTC().Format(time.DateOnly)
	prev := task.CompletedAt.UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	check("&from="+day+"&to="+day, 1)
	check("&from="+prev+"&to="+prev, 0)
	check("&agent_id=member:"+string(f.owner.ID), 1)
	check("&agent_id=member:"+string(f.child.ID), 0)
	check("&account_id=host:test", 1)
	check("&account_id=another-account", 0)
}

func TestUsageSummaryTaskAndTokensShareMidnightBoundary(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	close(owner.release)
	f.waitForSettled(t, owner.identity.TurnID)
	expectCompletion(t, f, owner.identity.AttemptID)
	db, err := f.openFixtureWriter()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE tasks SET completed_at='2026-09-07T02:30:00.000000000Z' WHERE id=?", f.task.ID); err != nil {
		t.Fatal(err)
	}
	calls := `[
        {"time":"2026-09-06T03:59:59.999999999Z","input":1},
        {"time":"2026-09-06T04:00:00Z","input":2},
        {"time":"2026-09-07T02:30:00Z","input":4},
        {"time":"2026-09-07T03:00:00Z","input":8}
    ]`
	if _, err := db.Exec(`UPDATE turns SET receipt_json=json_set(receipt_json,'$.usage_calls',json(?)) WHERE id=?`, calls, owner.identity.TurnID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		date      string
		input     int64
		completed int
	}{
		{"2026-09-05", 1, 0}, {"2026-09-06", 6, 1}, {"2026-09-07", 8, 0},
	} {
		path := "/api/v1/me/usage?summary=model&timezone=America%2FSantiago&from=" + tc.date + "&to=" + tc.date
		got := libraryResponse[domain.UsageSummaryReport](t, f.request("GET", path, "", "", ""), http.StatusOK)
		if got.Totals.CompletedTasks == nil || *got.Totals.CompletedTasks != tc.completed || got.Totals.Input != tc.input ||
			len(got.Days) != 1 || got.Days[0].Date != tc.date || got.Days[0].Input != tc.input {
			t.Errorf("%s 日期范围与完成任务不符 %+v", tc.date, got)
		}
	}
}
