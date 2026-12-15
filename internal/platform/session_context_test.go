package platform_test

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/webassets"
)

func contextSampleFixture(t *testing.T) (fixture, domain.Member) {
	t.Helper()
	f := newFixture(t)
	worker := f.member(t, "上下文助手", domain.Permanent)
	var calls atomic.Int32
	f.p.run = func(_ context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: "native"})
		latest, peak := int64(42_000), int64(51_000)
		observation := &domain.ContextWindowObservation{NativeSessionID: "native", Generation: req.ContextGeneration,
			Model: "example-model", Basis: domain.ContextWindowSampled, WindowTokens: 100_000, LatestTokens: &latest, PeakTokens: &peak, ObservedAt: at}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at, NativeSessionID: "native",
			Text: "收到", FirstCallUsage: &domain.Usage{InputTokens: 101}, Usage: &domain.Usage{InputTokens: 812345, CacheReadTokens: 245}}
		switch calls.Add(1) {
		case 2:
			latest, observation.PeakTokens, observation.Basis = 13_000, nil, domain.ContextWindowEstimated
			actual, estimate, subscription := 0.0, 0.0045, 0.001
			receipt.Usage = &domain.Usage{InputTokens: 40, OutputTokens: 10, CacheReadTokens: 7}
			receipt.UsageCalls = []domain.UsageCall{
				{Time: at, Model: "model-a", UsageTokens: domain.UsageTokens{Input: 5, Output: 1, CacheRead: 2, CacheWrite: 2}, CostBasis: domain.UsageActual, CostUSD: &actual},
				{Time: at, Model: "model-b", UsageTokens: domain.UsageTokens{Input: 10, Output: 5, CacheRead: 2, CacheWrite: 3}, CostBasis: domain.UsageEstimated, CostUSD: &estimate},
				{Time: at, Model: "model-c", UsageTokens: domain.UsageTokens{Input: 13, Output: 4, CacheRead: 3}, CostBasis: domain.UsageSubscription, CostUSD: &subscription},
			}
		case 3:
			observation.Generation = "older-generation"
		case 4:
			observation = nil
		}
		receipt.ContextWindow = observation
		return receipt, err
	}
	f.executor = compactionProvider{testProvider: f.p, compact: func(context.Context) domain.CompactionReceipt {
		write := int64(1)
		return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: "native",
			Accounting: &domain.InferenceAccounting{Usage: &domain.Usage{InputTokens: 20, OutputTokens: 5, CacheReadTokens: 3}, CacheWriteTokens: &write, Complete: true}}
	}}
	startStructuredFixture(t, &f, nil)
	return f, worker
}

func TestSessionContextHistoryHTTP(t *testing.T) {
	f, worker := contextSampleFixture(t)
	_, first := postCompactionHistory(t, f, f.scope, worker.ID, "不应返回的私有原文", 1, false)
	api := libraryAPI(t, f)
	path := "/sessions/" + string(first.SessionID) + "/context"
	read := func(query string) domain.SessionContext {
		t.Helper()
		w := libraryRequest(t, api, http.MethodGet, channelAPI(f.scope)+path+query, "", "", nil)
		for _, secret := range []string{"不应返回的私有原文", "native_session_id", first.ContextGeneration, "812345", "receipt_json"} {
			if secret != "" && strings.Contains(w.Body.String(), secret) {
				t.Fatal("会话详情泄露了私有原文、原生身份或整轮消耗")
			}
		}
		return libraryResponse[domain.SessionContext](t, w, http.StatusOK)
	}
	initial := read("")
	if initial.SessionID != first.SessionID || initial.Window == nil || initial.Window.LatestTokens == nil || *initial.Window.LatestTokens != 42_000 ||
		initial.Window.PeakTokens == nil || *initial.Window.PeakTokens != 51_000 || initial.Window.Basis != domain.ContextWindowSampled ||
		initial.Window.WindowTokens != 100_000 || len(initial.Items) != 0 {
		t.Fatalf("预期本轮实测窗口，得到 %+v", initial)
	}
	compact := func(k string) {
		t.Helper()
		if _, err := f.s.CompactSession(f.ctx, f.scope, first.SessionID, key(k)); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			detail := read("")
			return len(detail.Items) > 0 && detail.Items[0].State == domain.CompactionCompleted
		})
	}
	compact("第一次压缩")
	pending := read("")
	if pending.Window != nil || len(pending.Items) != 1 || pending.Items[0].FirstAfter != nil || pending.Items[0].Trigger != domain.CompactionManual ||
		pending.Items[0].Mode != "native" || pending.Items[0].Before == nil || pending.Items[0].Before.LatestTokens == nil ||
		*pending.Items[0].Before.LatestTokens != 42_000 || pending.Items[0].FinishedAt == nil {
		t.Fatalf("没有新回执时不应复用压缩前占用，得到 %+v", pending)
	}
	postCompactionHistory(t, f, f.scope, worker.ID, "压缩后首轮", 1, false)
	after := read("")
	if after.Window == nil || after.Window.PeakTokens != nil || after.Window.Basis != domain.ContextWindowEstimated ||
		after.Items[0].FirstAfter == nil || after.Items[0].FirstAfter.LatestTokens == nil || *after.Items[0].FirstAfter.LatestTokens != 13_000 {
		t.Fatalf("应按回执区分估算与未知，得到 %+v", after)
	}
	compact("第二次压缩")
	postCompactionHistory(t, f, f.scope, worker.ID, "错误代次", 1, false)
	page := read("?limit=1")
	if page.Window != nil || len(page.Items) != 1 || page.Items[0].FirstAfter != nil || page.Items[0].RequestID == after.Items[0].RequestID || page.NextCursor == "" {
		t.Fatalf("不能采用旧代次回执 %+v", page)
	}
	older := read("?limit=1&before=" + url.QueryEscape(page.NextCursor))
	if len(older.Items) != 1 || older.Items[0].RequestID != after.Items[0].RequestID || older.NextCursor != "" {
		t.Fatalf("压缩记录分页重复或遗漏 %+v", older)
	}
	postCompactionHistory(t, f, f.scope, worker.ID, "没有窗口证据", 1, false)
	if read("").Window != nil {
		t.Fatal("缺少窗口回执时不能回填旧数据")
	}
	other := runtimeFixtureChannel(t, f, "同项目其他频道")
	if w := libraryRequest(t, api, http.MethodGet, channelAPI(other)+path, "", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("跨频道查询 %d", w.Code)
	}
	archive := true
	if _, err := f.s.UpdateChannel(f.ctx, f.scope, domain.ScopeUpdate{Archived: &archive}, key("archive context")); err != nil {
		t.Fatal(err)
	}
	if w := libraryRequest(t, api, http.MethodGet, channelAPI(f.scope)+path, "", "", nil); w.Code != http.StatusConflict {
		t.Fatalf("归档后仍暴露详情 %d", w.Code)
	}
}

func TestSessionContextFailedNativeFallback(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "失败回执", domain.Permanent)
	transport := compactionProvider{testProvider: f.p, compact: func(context.Context) domain.CompactionReceipt {
		return domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: "native"}
	}}
	s, err := platform.New(f.serviceConfig, f.db, transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f.s = s
	if err := s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	_, first := postCompactionHistory(t, f, f.scope, member.ID, "无摘要服务", 1, false)
	if _, err := s.CompactSession(f.ctx, f.scope, first.SessionID, key("native fallback")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		detail, err := s.SessionContext(f.ctx, f.scope, first.SessionID, domain.PageQuery{})
		return err == nil && len(detail.Items) == 1 && detail.Items[0].NativeFailedAt != nil &&
			detail.Items[0].Mode == "structured" && detail.Items[0].State == domain.CompactionFailed && detail.Items[0].FinishedAt != nil
	})
}

func TestSessionContextBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_SESSION_CONTEXT_E2E") != "1" {
		t.Skip("设置 AW_RUN_SESSION_CONTEXT_E2E=1 运行浏览器验收")
	}
	f, worker := contextSampleFixture(t)
	_, first := postCompactionHistory(t, f, f.scope, worker.ID, "首轮实测", 1, false)
	if _, err := f.s.CompactSession(f.ctx, f.scope, first.SessionID, key("first browser compaction")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
		return err == nil && len(page.Items) == 1 && page.Items[0].CompactionState == domain.CompactionCompleted
	})
	messages, second := postCompactionHistory(t, f, f.scope, worker.ID, "后续首轮", 1, false)
	report, err := f.s.Usage(f.ctx, domain.UsageQuery{Scope: f.scope, SessionID: first.SessionID})
	want := domain.UsageTotals{Calls: 3, Aggregates: 2, ActualCosts: 1, EstimatedCosts: 1, SubscriptionCosts: 1,
		EstimatedUSD: 0.0045, SubscriptionUSD: 0.001, UnknownCosts: 2, UnknownCacheWrites: 1,
		UsageTokens: domain.UsageTokens{Input: 812144, Output: 15, CacheRead: 255, CacheWrite: 6}}
	if err != nil || first.SessionID != second.SessionID || report.Totals != want || len(report.Items) != 5 ||
		report.Items[0].MessageID != messages[0].ID || report.Items[3].Kind != "compaction" {
		t.Fatalf("会话账本与运行或压缩回执不符 %+v %v", report, err)
	}
	t.Logf("会话 %s 原消息 %s 账本 %+v", first.SessionID, messages[0].ID, report.Totals)
	assets, err := webassets.Open("../../web/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = assets.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server, err := httpapi.NewServerWithConfig(httpapi.Config{Address: listener.Addr().String()}, f.s, assets)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	evidence := os.Getenv("AW_SESSION_CONTEXT_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, "session-context")
	cmd.Dir = evidence
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("浏览器验收失败 %v %s", err, out)
	}
	detail, err := f.s.SessionContext(f.ctx, f.scope, first.SessionID, domain.PageQuery{})
	if err != nil || len(detail.Items) != 2 || detail.Items[0].State != domain.CompactionCompleted || detail.Window != nil {
		t.Fatalf("浏览器手动压缩后未读到正确状态 %+v %v", detail, err)
	}
}
