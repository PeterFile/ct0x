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

func TestParallelTraceBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_PARALLEL_TRACE_E2E") != "1" {
		t.Skip("set AW_RUN_PARALLEL_TRACE_E2E=1 to run the local Chromium flow")
	}
	f := newFixture(t)
	owner := f.member(t, "范围核对", domain.Permanent)
	peer := f.member(t, "样本检查", domain.Permanent)
	api := collaborationFixture{fixture: f, server: libraryAPI(t, f), running: make(chan taskRun, 4), wait: 10 * time.Second}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		start := time.Now().UTC()
		native := "trace-" + string(req.SessionID)
		result := domain.ExecutionReceipt{Process: process, AcceptedAt: &start, NativeSessionID: native,
			Usage: &domain.Usage{InputTokens: 40, CacheReadTokens: 8, OutputTokens: 5}}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &start, NativeSessionID: native}); err != nil {
			return result, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return result, err
		}
		if id.MemberID == peer.ID {
			step := domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &domain.ProviderToolActivity{
				Key: "private-read", Kind: domain.LiveRead, State: domain.LiveToolRunning, LiveToolDetails: domain.LiveToolDetails{Summary: "样本.csv"},
			}}
			if err := emit(domain.ProviderEvent{Activity: &step}); err != nil {
				return result, err
			}
		}
		run := taskRun{request: req, identity: id, outcome: make(chan domain.RunState, 1)}
		api.running <- run
		select {
		case result.State = <-run.outcome:
		case <-ctx.Done():
			return result, ctx.Err()
		}
		finish := time.Now().UTC()
		result.FinishedAt = &finish
		if id.MemberID == peer.ID {
			actual, estimated := 0.0, .002
			result.Usage = &domain.Usage{InputTokens: 34, CacheReadTokens: 13, OutputTokens: 6}
			result.UsageCalls = []domain.UsageCall{
				{Time: start, Model: "demo/atlas", UsageTokens: domain.UsageTokens{Input: 13, Output: 4, CacheRead: 6, CacheWrite: 1}, CostBasis: domain.UsageActual, CostUSD: &actual},
				{Time: finish, Model: "demo/swift", UsageTokens: domain.UsageTokens{Input: 5, Output: 2, CacheRead: 7, CacheWrite: 2}, CostBasis: domain.UsageEstimated, CostUSD: &estimated},
			}
		}
		return result, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.message(t, domain.MessageInput{Content: "请分别核对工作日和周末样本", RecipientMemberIDs: []domain.ID{owner.ID, peer.ID}}, key("parallel"))
	first, second := api.next(t), api.next(t)
	if first.identity.MemberID == peer.ID {
		first, second = second, first
	}
	question := reportSharedGap(t, api, first, "内部样本范围", "pause")
	finish := func(run taskRun, state domain.RunState) {
		run.outcome <- state
		waitFor(t, func() bool {
			record, err := f.s.AgentRun(f.ctx, run.identity.TurnID)
			return err == nil && record.State == state
		})
	}
	finish(first, domain.RunSucceeded)
	if _, err := f.s.AnswerDecision(f.ctx, question.ID, domain.AnswerInput{Version: question.Version, Text: "只看内部样本"}, key("resume")); err != nil {
		t.Fatal(err)
	}
	next := api.next(t)
	finish(second, domain.RunFailed)
	finish(next, domain.RunSucceeded)
	trace := getTrace(t, api, next)
	if len(trace.Runs) != 3 || len(trace.Links) != 1 || trace.Links[0].ToRunID != next.identity.TurnID || trace.Links[0].FromRunID != first.identity.TurnID || trace.Links[0].State != "answered" {
		t.Fatalf("待答与恢复记录不符 %+v", trace)
	}
	totals := trace.Stats.Usage
	if trace.Stats.ElapsedMS == nil || trace.Stats.FailedRuns != 1 || totals.Aggregates != 2 || totals.Calls != 2 ||
		totals.Input != 82 || totals.Output != 16 || totals.CacheRead != 29 || totals.CacheWrite != 3 ||
		totals.ActualCosts != 1 || totals.ActualUSD != 0 || totals.EstimatedCosts != 1 || totals.EstimatedUSD != .002 || totals.UnknownCosts != 2 {
		t.Fatalf("追踪缺少真实耗时、失败或整轮用量 %+v", trace.Stats)
	}
	evidence := os.Getenv("AW_PARALLEL_TRACE_EVIDENCE")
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
	command := exec.CommandContext(t.Context(), "bash", filepath.Join(scripts, "live-chat.sh"), "http://"+listener.Addr().String(), scripts, "parallel-trace")
	command.Dir = evidence
	if out, err := command.CombinedOutput(); err != nil {
		receipt, _ := os.ReadFile(filepath.Join(evidence, "browser-receipt.txt"))
		t.Fatalf("协作追踪浏览器验收失败：%v\n%s\n%s", err, out, receipt)
	}
	runs, err := f.s.AgentRuns(f.ctx, f.scope, "", domain.PageQuery{})
	if err != nil || len(runs.Items) != 3 {
		t.Fatalf("回放后共 %d 轮，错误 %v", len(runs.Items), err)
	}
}
