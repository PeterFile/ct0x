package platform_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

const budgetsPath = "/api/v1/me/budgets"

func budgetConfig() domain.BudgetConfig {
	return domain.BudgetConfig{
		Limits: []domain.BudgetLimit{{Scope: domain.WorkspaceBudget, LimitUSD: 0.3}},
		Rates:  []domain.BudgetRate{{ProviderID: "test", InputUSDPerMillion: 100, OutputUSDPerMillion: 200, InputTokens: 1000, OutputTokens: 500}},
	}
}

func TestBudgetConfigurationHTTP(t *testing.T) {
	f := newFixture(t)
	m := f.member(t, "测试成员", domain.Permanent)
	server := libraryAPI(t, f)
	get := func(s string) *domain.BudgetReport {
		t.Helper()
		out := libraryResponse[domain.BudgetReport](t, libraryRequest(t, server, http.MethodGet, budgetsPath+s, "", "", nil), 200)
		return &out
	}
	empty := get("")
	if empty.Revision != 0 || empty.Limits == nil || empty.Rates == nil || empty.Pending == nil {
		t.Fatalf("empty %+v", empty)
	}
	targets := libraryResponse[domain.Page[domain.BudgetTarget]](t, libraryRequest(t, server, http.MethodGet, budgetsPath+"/targets?scope=member&q=测试", "", "", nil), 200)
	if len(targets.Items) != 1 || targets.Items[0].ID != m.ID || targets.Items[0].ProjectName != "测试" || targets.Items[0].ChannelName != "群" {
		t.Fatalf("targets %+v", targets)
	}
	config := budgetConfig()
	config.Limits = append(config.Limits, domain.BudgetLimit{Scope: domain.MemberBudget, TargetID: m.ID, LimitUSD: 1}, domain.BudgetLimit{Scope: domain.ProjectBudget, TargetID: f.scope.ProjectID, LimitUSD: 2})
	put := func(idem string, body domain.BudgetConfig, status int) {
		t.Helper()
		r := libraryRequest(t, server, http.MethodPut, budgetsPath, idem, "", body)
		if r.Code != status {
			t.Fatalf("PUT %d %s", r.Code, r.Body.String())
		}
	}
	put("save", config, 200)
	put("save", config, 200)
	put("stale", config, 409)
	r := get("")
	if r.Revision != 1 || len(r.Limits) != 3 || r.Limits[1].TargetName != "测试成员" || r.Limits[2].RemainingUSD != 2 || len(r.Rates) != 1 {
		t.Fatalf("report %+v", r)
	}
	config.Revision = 1
	config.Rates = append(config.Rates, config.Rates[0])
	put("duplicate", config, 400)
	config.Rates = []domain.BudgetRate{}
	config.Limits = append(config.Limits, config.Limits[0])
	put("duplicatelimit", config, 400)
	config.Limits = []domain.BudgetLimit{{Scope: domain.WorkspaceBudget, LimitUSD: .0000001}}
	put("precision", config, 400)
	config.Limits = []domain.BudgetLimit{}
	put("clear", config, 200)
	if r = get(""); r.Revision != 2 || len(r.Rates) != 0 || len(r.Limits) != 0 {
		t.Fatalf("clear %+v", r)
	}
}

func waitBudgetStop(t *testing.T, f fixture, member domain.ID, reason string) {
	t.Helper()
	waitFor(t, func() bool {
		runs, err := f.s.AgentRuns(f.ctx, f.scope, member, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range runs.Items {
			if run.State == domain.RunNotStarted && strings.Contains(run.Reason, reason) {
				return true
			}
		}
		return false
	})
	select {
	case <-f.p.runs:
		t.Fatal("budget refusal reached provider")
	default:
	}
}

func TestBudgetConcurrentMembers(t *testing.T) {
	f := newFixture(t)
	a := f.member(t, "甲", domain.Permanent)
	b := f.member(t, "乙", domain.Permanent)
	release := make(chan struct{})
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r, err := noNativeFixture(ctx, req, emit)
		select {
		case <-ctx.Done():
			return r, ctx.Err()
		case <-release:
		}
		r.Accounting = &domain.InferenceAccounting{Complete: true, Cost: &domain.MonetaryCost{Basis: domain.CostProviderReported, Currency: "USD", Amount: "0.04"}}
		return r, err
	}
	config := budgetConfig()
	config.Limits = append(config.Limits, domain.BudgetLimit{Scope: domain.MemberBudget, TargetID: a.ID, LimitUSD: 1})
	if _, err := f.s.SaveBudgets(f.ctx, config, key("save")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(member domain.ID, body string) domain.ID {
		return f.message(t, domain.MessageInput{Content: body, RecipientMemberIDs: []domain.ID{member}}, key(body)).Message.ID
	}
	first := send(a.ID, "first")
	nextRun(t, f.p)
	send(b.ID, "second")
	waitBudgetStop(t, f, b.ID, "剩余预算不足")
	r, err := f.s.Budgets(f.ctx)
	if err != nil || r.Limits[0].ReservedUSD != .2 || r.Limits[0].RemainingUSD != .1 || r.Limits[1].ReservedUSD != .2 || len(r.Pending) != 0 {
		t.Fatalf("in flight %+v %v", r, err)
	}
	close(release)
	waitForContextRun(t, f, f.scope, a.ID, first)
	ok := send(b.ID, "third")
	nextRun(t, f.p)
	waitForContextRun(t, f, f.scope, b.ID, ok)
	r, err = f.s.Budgets(f.ctx)
	if err != nil || r.Limits[0].ActualUSD != .08 || r.Limits[0].ReservedUSD != 0 || r.Limits[1].ActualUSD != .04 {
		t.Fatalf("settled %+v %v", r, err)
	}
}

func TestBudgetMissingPriceAndReconciliation(t *testing.T) {
	f := newFixture(t)
	m := f.member(t, "甲", domain.Permanent)
	config := budgetConfig()
	config.Rates = []domain.BudgetRate{}
	if _, err := f.s.SaveBudgets(f.ctx, config, key("first")); err != nil {
		t.Fatal(err)
	}
	f.p.run = func(ctx context.Context, req domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		r, err := noNativeFixture(ctx, req, emit)
		r.Accounting = &domain.InferenceAccounting{Complete: false}
		return r, err
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	in := domain.MessageInput{Content: "执行", RecipientMemberIDs: []domain.ID{m.ID}}
	f.message(t, in, key("missing"))
	waitBudgetStop(t, f, m.ID, "未配置当前模型单价")
	config = budgetConfig()
	config.Revision = 1
	if _, err := f.s.SaveBudgets(f.ctx, config, key("price")); err != nil {
		t.Fatal(err)
	}
	trigger := f.message(t, in, key("priced"))
	nextRun(t, f.p)
	run := waitForContextRun(t, f, f.scope, m.ID, trigger.Message.ID)
	r, err := f.s.Budgets(f.ctx)
	if err != nil || len(r.Pending) != 1 || r.Pending[0].TurnID != run.ID || r.Limits[0].ReservedUSD != .2 {
		t.Fatalf("pending %+v %v", r, err)
	}
	server := libraryAPI(t, f)
	body := map[string]any{"turn_id": run.ID, "actual_usd": .05}
	for _, k := range []string{"settle", "settle", "duplicate"} {
		w := libraryRequest(t, server, http.MethodPost, budgetsPath+"/settle", k, "", body)
		if k == "duplicate" {
			if w.Code != 409 {
				t.Fatalf("duplicate: %d", w.Code)
			}
			continue
		}
		r = libraryResponse[domain.BudgetReport](t, w, 200)
		if len(r.Pending) != 0 || r.Limits[0].ActualUSD != .05 || r.Limits[0].RemainingUSD != .25 {
			t.Fatalf("reconciled %+v", r)
		}
	}
}

func TestBudgetScopedPeriods(t *testing.T) {
	f := newFixture(t)
	at := time.Date(2026, 4, 29, 23, 59, 0, 0, time.Local)
	turn := domain.Turn{ID: "a", Scope: f.scope, MemberID: "m", TaskID: "t", CreatedAt: at}
	c := budgetConfig()
	c.Limits = append(c.Limits, domain.BudgetLimit{Scope: domain.MemberBudget, TargetID: "m", LimitUSD: 1}, domain.BudgetLimit{Scope: domain.TaskBudget, TargetID: "t", LimitUSD: .2}, domain.BudgetLimit{Scope: domain.ProjectBudget, TargetID: turn.ProjectID, LimitUSD: 1})
	err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
		if err := tx.SaveBudgetConfig(c); err != nil {
			return err
		}
		return tx.ReserveBudget(turn, c.Rates[0], 200000)
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(when time.Time, expected []float64) {
		t.Helper()
		turn.CreatedAt = when
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			report, err := platform.ExecutionBudget(r, turn)
			if err != nil {
				return err
			}
			if len(report.Limits) != len(expected) {
				t.Fatalf("limits %+v", report)
			}
			for i, v := range expected {
				if report.Limits[i].RemainingUSD != v {
					t.Fatalf("at %s: %+v", when, report.Limits)
				}
			}
			amount, err := platform.EstimateBudget(report, "test", "")
			if !errors.Is(err, domain.Conflict) || amount != 200000 {
				t.Fatalf("task guard %d %v", amount, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(at, []float64{.1, .8, 0, .8})
	check(at.Add(time.Minute), []float64{.1, 1, 0, .8})
	check(at.AddDate(0, 0, 2), []float64{.3, 1, 0, 1})
}

func TestBudgetTaskCanRestartAfterRefusal(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "测试任务", domain.Permanent)
	task, err := f.s.CreateTask(f.ctx, f.scope, domain.TaskInput{Title: "任务预算", AssigneeMemberID: member.ID}, key("task"))
	if err != nil {
		t.Fatal(err)
	}
	config := budgetConfig()
	config.Limits = []domain.BudgetLimit{{Scope: domain.TaskBudget, TargetID: task.ID, LimitUSD: 0.01}}
	if _, err := f.s.SaveBudgets(f.ctx, config, key("limit")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("start")); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	waitBudgetStop(t, f, member.ID, "剩余预算不足")
	config.Revision = 1
	config.Limits[0].LimitUSD = 1
	if _, err := f.s.SaveBudgets(f.ctx, config, key("raise")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartAttempt(f.ctx, f.scope, task.ID, domain.AttemptInput{}, key("retry")); err != nil {
		t.Fatal(err)
	}
	nextRun(t, f.p)
	waitFor(t, func() bool {
		r, err := f.s.Budgets(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return r.Limits[0].ReservedUSD == 0 && r.Limits[0].EstimatedUSD == 0.0321
	})
}
