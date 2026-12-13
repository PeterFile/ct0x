package platform_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRunTraceStatsParallel(t *testing.T) {
	f := newFixture(t)
	first := f.member(t, "检查成员", domain.Permanent)
	second := f.member(t, "整理成员", domain.Permanent)
	api := collaborationFixture{fixture: f, server: libraryAPI(t, f), running: make(chan taskRun, 2)}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		at := time.Now().UTC()
		r := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process, AcceptedAt: &at, NativeSessionID: "内部样本"}
		if err := emit(domain.ProviderEvent{Process: &process, AcceptedAt: &at, NativeSessionID: r.NativeSessionID}); err != nil {
			return r, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return r, err
		}
		run := taskRun{identity: id, release: make(chan struct{})}
		api.running <- run
		select {
		case <-run.release:
		case <-ctx.Done():
			return r, ctx.Err()
		}
		if id.MemberID == first.ID {
			for _, call := range []domain.ProviderToolActivity{
				{Key: "内部样本", Kind: domain.LiveRead, State: domain.LiveToolRunning},
				{Key: "内部样本", Kind: domain.LiveRead, State: domain.LiveToolFailed},
				{Key: "内部样本", Kind: domain.LiveRead, State: domain.LiveToolFailed},
				{Key: "未执行", Kind: domain.LiveCommand, State: domain.LiveToolPending},
			} {
				if err := emit(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveWorking, Tool: &call}}); err != nil {
					return r, err
				}
			}
			actual, subscription := 0.125, 0.25
			r.UsageCalls = []domain.UsageCall{
				{Time: at, Model: "vendor/model-1", UsageTokens: domain.UsageTokens{Input: 9, Output: 2, CacheRead: 3}, CostBasis: domain.UsageActual, CostUSD: &actual},
				{Time: at.Add(time.Microsecond), Model: "model-2", UsageTokens: domain.UsageTokens{Input: 3, Output: 1, CacheWrite: 7}, CostBasis: domain.UsageSubscription, CostUSD: &subscription},
			}
			r.FirstCallUsage = &domain.Usage{InputTokens: 12, OutputTokens: 2, CacheReadTokens: 3}
			r.Usage = &domain.Usage{InputTokens: 22, OutputTokens: 3, CacheReadTokens: 3}
		} else {
			write := int64(3)
			r.State = domain.RunFailed
			r.Reason = "内部样本"
			r.Accounting = &domain.InferenceAccounting{Complete: true, ResponseIDs: []string{"内部样本"}, Usage: &domain.Usage{InputTokens: 20, OutputTokens: 4, CacheReadTokens: 12}, CacheWriteTokens: &write,
				Cost: &domain.MonetaryCost{Amount: "0.5", Currency: "USD", Basis: domain.CostCLIEstimate}}
		}
		end := time.Now().UTC()
		r.FinishedAt = &end
		return r, nil
	}
	f.message(t, domain.MessageInput{Content: "并行检查", RecipientMemberIDs: []domain.ID{first.ID, second.ID}}, key("trace pair"))
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	a, b := api.next(t), api.next(t)
	open := getTrace(t, api, a)
	if len(open.Runs) != 2 || open.Stats.ElapsedMS != nil || open.Stats.IncompleteUsageRuns != 2 || open.Stats.IncompleteToolRuns != 2 || open.Stats.FailedRuns != 0 {
		t.Fatalf("活动轮不应产生结束时间或失败 %+v", open)
	}
	close(a.release)
	close(b.release)
	waitFor(t, func() bool {
		for _, id := range []domain.ID{a.identity.TurnID, b.identity.TurnID} {
			run, err := f.s.AgentRun(f.ctx, id)
			if err != nil || run.State != domain.RunSucceeded && run.State != domain.RunFailed {
				return false
			}
		}
		return true
	})
	trace := getTrace(t, api, b)
	report := func(q string) domain.UsageTotals {
		return response[domain.UsageReport](t, api.request("GET", "/api/v1/me/usage"+q, "", "", ""), http.StatusOK).Totals
	}
	totals := trace.Stats.Usage
	if totals != report("") || totals.Calls != 2 || totals.Aggregates != 1 || totals.Input != 17 || totals.Output != 7 || totals.CacheRead != 15 || totals.CacheWrite != 10 ||
		totals.ActualUSD != 0.125 || totals.EstimatedUSD != 0.5 || totals.SubscriptionUSD != 0.25 || trace.Stats.IncompleteUsageRuns != 0 {
		t.Fatalf("追踪和账本计量不同 %+v", trace.Stats)
	}
	if trace.Stats.FailedRuns != 1 || trace.Stats.ToolCalls != 1 || trace.Stats.FailedTools != 1 || trace.Stats.IncompleteToolRuns != 1 {
		t.Fatalf("工具失败、排队和运行失败混算 %+v", trace.Stats)
	}
	var last time.Time
	for _, run := range trace.Runs {
		if run.Stats.Usage != report("?run_id="+string(run.ID)) || run.FinishedAt == nil || run.Stats.ElapsedMS == nil || *run.Stats.ElapsedMS != run.FinishedAt.Sub(run.CreatedAt).Milliseconds() {
			t.Fatalf("轮次用量或时间归属错误 %+v", run)
		}
		if run.MemberID == first.ID {
			if run.Stats.FailedRuns != 0 || run.Stats.FailedTools != 1 || len(run.UsageCalls) != 2 || run.UsageCalls[0].Model != "vendor/model-1" || run.UsageCalls[1].CacheWrite != 7 || run.UsageCalls[0].Time.IsZero() {
				t.Fatalf("逐次计量不符 %+v", run)
			}
		} else if run.Stats.FailedRuns != 1 || run.Stats.FailedTools != 0 || len(run.UsageCalls) != 0 || run.Stats.Usage.Aggregates != 1 {
			t.Fatalf("整轮计量推断成单次调用 %+v", run)
		}
		if run.FinishedAt.After(last) {
			last = *run.FinishedAt
		}
	}
	if trace.Stats.ElapsedMS == nil || *trace.Stats.ElapsedMS != last.Sub(trace.Runs[0].CreatedAt).Milliseconds() {
		t.Fatalf("并行时长被重复累加 %+v", trace.Stats)
	}
}

func TestRunTraceStatsCallsBounded(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "长对话", domain.Permanent)
	api := collaborationFixture{fixture: f, server: libraryAPI(t, f)}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r, err := noNativeFixture(ctx, req, emit)
		if err != nil {
			return r, err
		}
		at := time.Now().UTC()
		for i := range 527 {
			r.UsageCalls = append(r.UsageCalls, domain.UsageCall{Time: at.Add(time.Duration(i)), Model: "demo", UsageTokens: domain.UsageTokens{Input: 1}})
		}
		r.UsageCalls[0].Model = "https://invalid.test/内部样本"
		r.UsageCalls[1].Input = -1
		return r, nil
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	m := f.message(t, domain.MessageInput{Content: "长对话记录", RecipientMemberIDs: []domain.ID{member.ID}}, key("long-trace"))
	run := waitForContextRun(t, f, f.scope, member.ID, m.Message.ID)
	tr := getTrace(t, api, taskRun{identity: domain.ExecutionIdentity{Scope: f.scope, TurnID: run.ID}})
	row := tr.Runs[0]
	if len(row.UsageCalls) != 512 || !row.UsageCallsCropped || row.UsageCalls[0].Model != "" || row.UsageCalls[1].Model != "demo" ||
		tr.Stats.Usage.Input != 526 || tr.Stats.Usage.Calls != 526 || tr.Stats.Usage.UnknownCosts != 526 || tr.Stats.IncompleteUsageRuns != 1 {
		t.Fatalf("截断改变统计或泄露异常名称 %d %+v", len(row.UsageCalls), tr.Stats)
	}
}

func TestRunTraceStatsUncertainRetry(t *testing.T) {
	f := collaborationSetup(t, false)
	job := f.next(t)
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn, err := tx.Turn(job.identity.TurnID)
		if err != nil {
			return err
		}
		turn.ID, turn.State, turn.AcceptedAt, turn.Receipt = "never-launched", domain.RunNotStarted, nil, nil
		turn.CreatedAt = turn.CreatedAt.Add(-time.Second)
		turn.UpdatedAt = turn.CreatedAt.Add(time.Millisecond)
		turn.Process = domain.ProcessIdentity{}
		return tx.InsertTurn(turn)
	}); err != nil {
		t.Fatal(err)
	}
	job.outcome <- domain.RunUnknown
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, job.identity.TurnID)
		return err == nil && run.State == domain.RunUnknown
	})
	tr := getTrace(t, f, job)
	if len(tr.Runs) != 2 || len(tr.Links) != 1 || tr.Links[0].Kind != domain.TraceRetry || tr.Links[0].ToRunID != job.identity.TurnID ||
		tr.Stats.ElapsedMS != nil || tr.Runs[0].Stats.ElapsedMS != nil || tr.Runs[1].Stats.ElapsedMS != nil ||
		tr.Stats.FailedRuns != 0 || tr.Stats.Usage.Calls != 0 || tr.Stats.IncompleteUsageRuns != 2 || tr.Stats.IncompleteToolRuns != 2 {
		t.Fatalf("未启动与未知轮次被计成实际调用、耗时或失败 %+v", tr)
	}
}

func TestRunTraceStatsVisibleWindow(t *testing.T) {
	f := collaborationSetup(t, true)
	owner := f.next(t)
	close(owner.release)
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, owner.identity.TurnID)
		return err == nil && run.State == domain.RunSucceeded
	})
	if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		turn, err := tx.Turn(owner.identity.TurnID)
		if err != nil {
			return err
		}
		for i := range 200 {
			turn.ID = domain.ID(fmt.Sprintf("history-%03d", i))
			turn.CreatedAt = turn.CreatedAt.Add(time.Second)
			turn.UpdatedAt = turn.CreatedAt.Add(time.Millisecond)
			call := domain.UsageCall{Time: turn.CreatedAt, Model: "demo", UsageTokens: domain.UsageTokens{Output: 1}}
			if i == 0 {
				call.Output = 9999
			}
			turn.Receipt = &domain.ExecutionReceipt{State: turn.State, FinishedAt: &turn.UpdatedAt, UsageCalls: []domain.UsageCall{call, call, call}}
			if err := tx.InsertTurn(turn); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	trace := response[domain.RunTrace](t, f.request("GET", traceURL(owner), "", "", ""), http.StatusOK)
	points := 0
	for _, run := range trace.Runs {
		points += len(run.UsageCalls)
	}
	if !trace.Partial || len(trace.Runs) != 200 || trace.Runs[0].ID != owner.identity.TurnID || points != 512 ||
		trace.Stats.ElapsedMS != nil || trace.Stats.Usage.Calls != 597 || trace.Stats.Usage.Output != 597 {
		t.Fatalf("超限追踪未只统计可见轮次 %d %d %+v", len(trace.Runs), points, trace.Stats)
	}
	grants, err := f.s.Grants(f.ctx, f.scope, domain.PageQuery{})
	if err != nil || len(grants.Items) != 1 {
		t.Fatalf("授权数量 %d, %v", len(grants.Items), err)
	}
	if _, err := f.s.RevokeGrant(f.ctx, f.scope, grants.Items[0].ID, key("revoke-trace-usage")); err != nil {
		t.Fatal(err)
	}
	response[any](t, f.request("GET", traceURL(owner), "", "", ""), http.StatusNotFound)
}
