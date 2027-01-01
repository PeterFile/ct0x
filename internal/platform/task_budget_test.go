package platform_test

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSubareaInitialBudget(t *testing.T) {
	for _, tc := range []struct {
		name, refusal string
		amount        float64
	}{
		{"missing-price", "未配置当前模型单价", 1},
		{"insufficient", "剩余预算不足", 0.01},
		{"priced", "", 0.2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			owner := f.member(t, "复核", domain.Permanent)
			server := libraryAPI(t, f)
			path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID) + "/subareas"
			config := budgetConfig()
			if tc.name == "missing-price" {
				config.Rates = []domain.BudgetRate{}
				config.Limits = []domain.BudgetLimit{}
			}
			if _, err := f.s.SaveBudgets(f.ctx, config, key("existing")); err != nil {
				t.Fatal(err)
			}
			release := make(chan struct{})
			if tc.refusal == "" {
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
			}
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			body := map[string]any{"title": "首轮核对", "assignee_member_id": owner.ID, "initial_budget_usd": tc.amount}
			post := func(suffix string, status int) domain.Task {
				t.Helper()
				return libraryResponse[domain.Task](t, libraryRequest(t, server, http.MethodPost, path+suffix, "create", "", body), status)
			}
			task := post("", 201)
			for _, result := range []domain.Task{post("", 201), post("/receipt", 200)} {
				if result.ID != task.ID || result.InitialBudgetUSD == nil || *result.InitialBudgetUSD != tc.amount {
					t.Fatal("未找回原任务")
				}
			}
			body["initial_budget_usd"] = 2
			post("", 409)
			post("/receipt", 409)
			config.Revision = 1
			if w := libraryRequest(t, server, http.MethodPut, budgetsPath, "stale", "", config); w.Code != 409 {
				t.Fatalf("旧配置覆盖了新限额 %d", w.Code)
			}
			if tc.refusal != "" {
				waitBudgetStop(t, f, owner.ID, tc.refusal)
			} else {
				nextRun(t, f.p)
				r, err := f.s.Budgets(f.ctx)
				close(release)
				if err != nil || len(r.Limits) != 2 || r.Limits[0].ReservedUSD != 0.2 || r.Limits[1].ReservedUSD != 0.2 || r.Limits[1].RemainingUSD != 0 {
					t.Fatalf("首轮未同时预留工作区和任务预算 %+v %v", r, err)
				}
				waitFor(t, func() bool {
					r, err := f.s.Budgets(f.ctx)
					return err == nil && len(r.Limits) == 2 && r.Limits[1].ActualUSD == 0.04 && r.Limits[1].ReservedUSD == 0
				})
			}
			r, err := f.s.Budgets(f.ctx)
			if err != nil || r.Revision != 2 || len(r.Limits) != len(config.Limits)+1 || len(r.Rates) != len(config.Rates) ||
				len(config.Limits) > 0 && r.Limits[0].BudgetLimit != config.Limits[0] {
				t.Fatalf("原配置或版本不符 %+v %v", r, err)
			}
			if got := r.Limits[len(config.Limits)]; got.Scope != domain.TaskBudget || got.TargetID != task.ID || got.LimitUSD != tc.amount {
				t.Fatalf("任务限额不符 %+v", got)
			}
			if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 1 {
				t.Fatalf("创建了额外任务 %+v %v", tasks.Items, err)
			}
		})
	}
}

func TestSubareaBudgetAtomicityAndAuthority(t *testing.T) {
	f := newFixture(t)
	owner := f.member(t, "复核", domain.Permanent)
	server := libraryAPI(t, f)
	path := "/api/v1/projects/" + string(f.scope.ProjectID) + "/channels/" + string(f.scope.ChannelID)
	body := map[string]any{"title": "待核对", "assignee_member_id": owner.ID, "initial_budget_usd": 0.5}
	check := func(route, id, token string, status int) {
		t.Helper()
		if w := libraryRequest(t, server, http.MethodPost, path+route, id, token, body); w.Code != status {
			t.Fatalf("%s 创建返回 %d，期望 %d，%s", id, w.Code, status, w.Body.String())
		}
	}
	check("/tasks", "other-route", "", 400)
	check("/subareas", "member", "member", 403)
	for _, amount := range []float64{0, -1, 0.0000001, 1_000_001} {
		body["initial_budget_usd"] = amount
		check("/subareas", "invalid", "", 400)
	}
	body["initial_budget_usd"] = 0.5
	body["references"] = []domain.MessageReference{{Kind: "unknown"}}
	check("/subareas", "bad-message", "", 400)
	if tasks, err := f.s.Tasks(f.ctx, f.scope, domain.PageQuery{}); err != nil || len(tasks.Items) != 0 {
		t.Fatalf("失败后仍创建了任务 %+v %v", tasks.Items, err)
	}
	delete(body, "references")
	delete(body, "initial_budget_usd")
	check("/subareas", "legacy", "", 201)
	if r, err := f.s.Budgets(f.ctx); err != nil || r.Revision != 0 || len(r.Limits) != 0 {
		t.Fatalf("失败或未设置上限时改动了预算 %+v %v", r, err)
	}
}
