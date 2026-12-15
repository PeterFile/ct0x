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

func TestWorkspaceUsageBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_USAGE_E2E") != "1" {
		t.Skip("set AW_RUN_USAGE_E2E=1 to run local Chromium")
	}
	f := newFixture(t)
	first := f.member(t, "小雨", domain.Permanent)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "数据分析"}, key("analytics"))
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.s.CreateChannel(f.ctx, project.ID, domain.ChannelInput{Name: "群"}, key("analytics channel"))
	if err != nil {
		t.Fatal(err)
	}
	second := f
	second.scope = domain.Scope{ProjectID: project.ID, ChannelID: channel.ID}
	other := second.member(t, "小雨", domain.Permanent)
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		session := "fixture-" + string(req.SessionID)
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: session}); err != nil {
			return domain.ExecutionReceipt{}, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return domain.ExecutionReceipt{}, err
		}
		receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, FinishedAt: &at,
			NativeSessionID: session, Text: "本期汇总已完成", FirstCallUsage: &domain.Usage{InputTokens: 101},
			Usage: &domain.Usage{InputTokens: 3400, CacheReadTokens: 1200, OutputTokens: 123}}
		if id.MemberID == first.ID {
			now := at.Local()
			actual, estimate, subscription := 0.023, 0.00451, 0.00063
			receipt.Text = "费用按日期归类"
			receipt.UsageCalls = []domain.UsageCall{
				{Time: now.AddDate(0, 0, -6), Model: "swift-small", UsageTokens: domain.UsageTokens{Input: 1200, Output: 130, CacheRead: 220, CacheWrite: 50}, CostBasis: domain.UsageActual, CostUSD: &actual},
				{Time: now.AddDate(0, 0, -4), Model: "swift-small", UsageTokens: domain.UsageTokens{Input: 680, Output: 203, CacheRead: 1840, CacheWrite: 150}, CostBasis: domain.UsageEstimated, CostUSD: &estimate},
				{Time: now.AddDate(0, 0, -3), Model: "atlas/large", UsageTokens: domain.UsageTokens{Input: 841, Output: 487, CacheRead: 790, CacheWrite: 120}, CostBasis: domain.UsageSubscription, CostUSD: &subscription},
				{Time: now.AddDate(0, 0, -1), Model: "atlas/large", UsageTokens: domain.UsageTokens{Input: 1312, Output: 584, CacheRead: 2410, CacheWrite: 26}, CostBasis: domain.UsageUnknown},
			}
		}
		return receipt, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		workspace fixture
		member    domain.Member
		text      string
	}{{f, first, "请核对这一周的费用"}, {second, other, "请汇总本期账目"}} {
		m := item.workspace.message(t, domain.MessageInput{Content: item.text, RecipientMemberIDs: []domain.ID{item.member.ID}}, key(item.text))
		nextRun(t, f.p)
		run := waitForContextRun(t, item.workspace, item.workspace.scope, item.member.ID, m.Message.ID)
		t.Logf("项目 %s 频道 %s 消息 %s 执行 %s", item.workspace.scope.ProjectID, item.workspace.scope.ChannelID, m.Message.ID, run.ID)
	}
	report, err := f.s.Usage(f.ctx, domain.UsageQuery{})
	if err != nil || report.Totals.Calls != 4 || report.Totals.Aggregates != 1 || report.Totals.UnknownCosts != 2 ||
		report.Totals.UsageTokens != (domain.UsageTokens{Input: 6233, Output: 1527, CacheRead: 6460, CacheWrite: 346}) {
		t.Fatalf("工作区原始回执与账本不一致 %v %+v", err, report.Totals)
	}
	t.Logf("账本 %+v", report.Totals)
	verifyUsageBrowser(t, f, "usage", os.Getenv("AW_USAGE_E2E_EVIDENCE"))
}

func verifyUsageBrowser(t *testing.T, f fixture, flow, evidence string) {
	t.Helper()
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
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(root, "live-chat.sh"), "http://"+listener.Addr().String(), root, flow)
	command.Dir = evidence
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("工作区用量浏览器验收失败：%v\n%s", err, output)
	}
	t.Logf("工作区用量浏览器验收通过，证据目录 %s", evidence)
}
