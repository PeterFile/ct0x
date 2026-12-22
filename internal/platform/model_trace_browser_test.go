package platform_test

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/httpapi"
	"agentworkspace/internal/webassets"
)

func TestModelTraceBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_MODEL_TRACE_E2E") != "1" {
		t.Skip("设置 AW_RUN_MODEL_TRACE_E2E=1 运行模型追踪浏览器验证")
	}
	f := newFixture(t)
	member := f.member(t, "表格分析", domain.Permanent)
	f.fixtureChannel(t, "另一个频道", "trace-origin")
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		result, err := noNativeFixture(ctx, req, emit)
		if err != nil {
			return result, err
		}
		command := func(key string, state domain.LiveToolState) domain.ProviderToolActivity {
			return domain.ProviderToolActivity{Key: key, Kind: domain.LiveCommand, State: state, LiveToolDetails: domain.LiveToolDetails{Name: "bash"}}
		}
		for _, tool := range []domain.ProviderToolActivity{
			command("test-a", domain.LiveToolRunning), command("test-a", domain.LiveToolSucceeded),
			command("test-b", domain.LiveToolRunning), command("test-b", domain.LiveToolSucceeded),
			{Key: "内部编号", Kind: domain.LiveRead, State: domain.LiveToolRunning},
			{Key: "内部编号", Kind: domain.LiveRead, State: domain.LiveToolFailed},
			{Key: "尚未执行", Kind: domain.LiveCommand, State: domain.LiveToolPending},
		} {
			if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &tool}}); err != nil {
				return result, err
			}
		}
		actual, estimated, equivalent := 0.011, 0.0015, 0.0063
		start := time.Now().UTC()
		result.UsageCalls = []domain.UsageCall{
			{Time: start.Add(200 * time.Millisecond), Model: "demo/atlas", UsageTokens: domain.UsageTokens{Input: 1200, Output: 117, CacheRead: 318, CacheWrite: 40}, CostBasis: domain.UsageActual, CostUSD: &actual},
			{Time: start.Add(320 * time.Millisecond), Model: "demo/atlas", UsageTokens: domain.UsageTokens{Input: 120, Output: 30, CacheRead: 910}, CostBasis: domain.UsageEstimated, CostUSD: &estimated},
			{Time: start.Add(490 * time.Millisecond), Model: "demo/swift", UsageTokens: domain.UsageTokens{Input: 71, Output: 52, CacheRead: 30, CacheWrite: 55}, CostBasis: domain.UsageSubscription, CostUSD: &equivalent},
			{Time: start.Add(860 * time.Millisecond), Model: "https://invalid.test/内部样本", UsageTokens: domain.UsageTokens{Input: 11, Output: 2}, CostBasis: domain.UsageUnknown},
		}
		result.FirstCallUsage = &domain.Usage{InputTokens: 1558, CacheReadTokens: 318, OutputTokens: 117}
		end := start.Add(time.Second)
		result.Text = "样本已核对。"
		result.FinishedAt = &end
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	m := f.message(t, domain.MessageInput{Content: "核对这份样本", RecipientMemberIDs: []domain.ID{member.ID}}, key("model-trace"))
	run := waitForContextRun(t, f, f.scope, member.ID, m.Message.ID)
	trace, err := f.s.AgentRunTrace(f.ctx, run.ID)
	if err != nil || len(trace.Runs) != 1 || trace.Runs[0].MessageID != m.Message.ID || trace.Runs[0].ReplyMessageID == "" ||
		trace.Runs[0].ReplyMessageID != run.ReplyMessageID || len(trace.Runs[0].UsageCalls) != 4 || trace.Runs[0].UsageCalls[3].Model != "" ||
		trace.Stats.ToolCalls != 3 || trace.Stats.FailedTools != 1 || trace.Stats.FailedRuns != 0 ||
		trace.Stats.Usage.Input != 1402 || trace.Stats.Usage.Output != 201 || trace.Stats.Usage.CacheRead != 1258 ||
		trace.Stats.Usage.CacheWrite != 95 || trace.Stats.Usage.UnknownCosts != 1 {
		t.Fatalf("模型与工具回执不匹配 %+v %v", trace, err)
	}
	if run.Receipt == nil || len(run.Receipt.Tools) != 4 {
		t.Fatal("未取得完整的四条工具记录")
	}
	first := trace.Runs[0].UsageCalls[0].Time
	for _, tool := range run.Receipt.Tools {
		for _, stamp := range []string{tool.PendingAt, tool.StartedAt, tool.FinishedAt} {
			if stamp == "" {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil || !at.Before(first) {
				t.Fatalf("工具时间 %q 应早于首条模型记录 %v", stamp, first)
			}
		}
	}

	evidence := os.Getenv("AW_MODEL_TRACE_EVIDENCE")
	if evidence == "" {
		evidence = t.TempDir()
	}
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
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
	scripts, err := filepath.Abs("../../web/e2e")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), "http://"+listener.Addr().String(), scripts, "model-trace")
	command.Dir = evidence
	if out, err := command.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(evidence, "browser-receipt.txt"))
		t.Fatalf("模型追踪浏览器验收失败：%v\n%s\n%s", err, out, receipt)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
	if err != nil || len(runs.Items) != 1 {
		t.Fatalf("回放后共 %d 轮，错误 %v", len(runs.Items), err)
	}
}
