package platform

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"

	"agentworkspace/internal/domain"
)

func (s *Service) BudgetTargets(ctx context.Context, scope domain.BudgetScope, q string) (domain.Page[domain.BudgetTarget], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.BudgetTarget], error) {
		items, err := r.BudgetTargets(scope, strings.TrimSpace(q))
		return domain.Page[domain.BudgetTarget]{Items: items}, err
	})
}

func (s *Service) Budgets(ctx context.Context) (domain.BudgetReport, error) {
	return view(ctx, s, func(r domain.Reader) (domain.BudgetReport, error) {
		return budgetReport(r, now(), nil)
	})
}

func validUSD(v float64) bool {
	return v >= 0 && v <= 1e6 && math.Round(v*1e6)/1e6 == v
}

func checkBudget(r domain.Reader, c domain.BudgetConfig) error {
	if c.Limits == nil || c.Rates == nil || len(c.Limits) > 256 || len(c.Rates) > 256 {
		return domain.Invalid
	}
	type target struct {
		scope domain.BudgetScope
		id    domain.ID
	}
	targets := map[target]bool{}
	for _, limit := range c.Limits {
		key := target{limit.Scope, limit.TargetID}
		if !validUSD(limit.LimitUSD) || limit.LimitUSD == 0 || targets[key] {
			return domain.Invalid
		}
		targets[key] = true
		if _, err := r.BudgetTargetName(limit.Scope, limit.TargetID); err != nil {
			return err
		}
	}
	seen := map[[2]string]bool{}
	for _, rate := range c.Rates {
		k := [2]string{rate.ProviderID, rate.Model}
		if rate.Subscription || rate.ProviderID == "" || len(rate.ProviderID) > 256 || len(rate.Model) > 513 || seen[k] ||
			strings.TrimSpace(rate.ProviderID) != rate.ProviderID || strings.TrimSpace(rate.Model) != rate.Model ||
			strings.IndexFunc(rate.Model+rate.ProviderID, unicode.IsControl) >= 0 ||
			!validUSD(rate.InputUSDPerMillion) || !validUSD(rate.OutputUSDPerMillion) ||
			rate.InputUSDPerMillion+rate.OutputUSDPerMillion == 0 ||
			rate.InputTokens < 1 || rate.InputTokens > 10_000_000 || rate.OutputTokens < 1 || rate.OutputTokens > 10_000_000 {
			return domain.Problem{Code: domain.Invalid, Message: "请核对模型、单价和预计用量，每个模型只能设置一条价格"}
		}
		seen[k] = true
	}
	return nil
}

func persistBudget(tx domain.Transaction, events *[]domain.Event, c domain.BudgetConfig) error {
	c.Revision++
	if err := tx.SaveBudgetConfig(c); err != nil {
		return err
	}
	emit(events, domain.EventProvider, domain.Scope{}, "")
	return nil
}

func setInitialTaskBudget(tx domain.Transaction, events *[]domain.Event, id domain.ID, limit float64) error {
	c, err := tx.BudgetConfig()
	if err != nil {
		return err
	}
	c.Limits = append(c.Limits, domain.BudgetLimit{Scope: domain.TaskBudget, TargetID: id, LimitUSD: limit})
	if err := checkBudget(tx, c); err != nil {
		return err
	}
	return persistBudget(tx, events, c)
}

func (s *Service) SaveBudgets(ctx context.Context, c domain.BudgetConfig, m domain.Mutation) (domain.BudgetReport, error) {
	_, err := mutate(ctx, s, "save_budgets", domain.LocalUser, "", m, func(tx domain.Transaction, events *[]domain.Event) (struct{}, error) {
		current, err := tx.BudgetConfig()
		if err != nil {
			return struct{}{}, err
		}
		if current.Revision != c.Revision {
			return struct{}{}, domain.Problem{Code: domain.Conflict, Message: "预算配置已更新，请刷新后重试"}
		}
		if err := checkBudget(tx, c); err != nil {
			return struct{}{}, err
		}
		if c.Selections == nil {
			c.Selections = current.Selections
		} else if err := s.checkSelections(tx, c, current); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, persistBudget(tx, events, c)
	})
	if err != nil {
		return domain.BudgetReport{}, err
	}
	return s.Budgets(ctx)
}

func (s *Service) SettleBudget(ctx context.Context, id domain.ID, actual float64, m domain.Mutation) (domain.BudgetReport, error) {
	if id == "" || !validUSD(actual) {
		return domain.BudgetReport{}, domain.Invalid
	}
	_, err := mutate(ctx, s, "settle_budget", domain.LocalUser, id, m, func(tx domain.Transaction, _ *[]domain.Event) (struct{}, error) {
		if err := tx.SettleBudget(id, int64(math.Round(actual*1e6))); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
	if err != nil {
		return domain.BudgetReport{}, err
	}
	return s.Budgets(ctx)
}

func ExecutionBudget(r domain.Reader, t domain.Turn) (domain.BudgetReport, error) {
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now()
	}
	return budgetReport(r, t.CreatedAt, &t)
}

func budgetReport(r domain.Reader, at time.Time, t *domain.Turn) (domain.BudgetReport, error) {
	c, err := r.BudgetConfig()
	if err != nil {
		return domain.BudgetReport{}, err
	}
	report := domain.BudgetReport{Revision: c.Revision, Limits: []domain.BudgetBalance{}, Rates: c.Rates, Selections: c.Selections}
	for _, limit := range c.Limits {
		if t != nil && (limit.Scope == domain.ProjectBudget && limit.TargetID != t.ProjectID ||
			limit.Scope == domain.MemberBudget && limit.TargetID != t.MemberID ||
			limit.Scope == domain.TaskBudget && limit.TargetID != t.TaskID) {
			continue
		}
		var name string
		if t == nil {
			name, err = r.BudgetTargetName(limit.Scope, limit.TargetID)
			if errors.Is(err, domain.NotFound) {
				continue
			}
			if err != nil {
				return domain.BudgetReport{}, err
			}
		}
		v, err := r.BudgetSpending(limit, at)
		if err != nil {
			return domain.BudgetReport{}, err
		}
		remaining := int64(math.Round(limit.LimitUSD*1e6)) - v.ActualMicros - v.EstimatedMicros - v.ReservedMicros
		report.Limits = append(report.Limits, domain.BudgetBalance{
			BudgetLimit: limit, TargetName: name, ActualUSD: float64(v.ActualMicros) / 1e6, EstimatedUSD: float64(v.EstimatedMicros) / 1e6,
			ReservedUSD: float64(v.ReservedMicros) / 1e6, RemainingUSD: float64(remaining) / 1e6,
		})
	}
	if t == nil {
		report.Pending, err = r.PendingCharges()
	}
	return report, err
}

func EstimateBudget(report domain.BudgetReport, providerID, model string) (int64, error) {
	_, micros, err := budgetQuote(report, providerID, model)
	return micros, err
}

func budgetQuote(report domain.BudgetReport, providerID, model string) (domain.BudgetRate, int64, error) {
	for _, rate := range report.Rates {
		if rate.ProviderID != providerID || rate.Model != model {
			continue
		}
		amount := rate.EstimateMicros(rate.InputTokens, rate.OutputTokens)
		for _, limit := range report.Limits {
			if int64(math.Round(limit.RemainingUSD*1e6)) < amount {
				return rate, amount, domain.Problem{Code: domain.Conflict, Message: "剩余预算不足，已阻止本轮执行。请在用量分析的「设置消费上限」中核对预算和预留金额"}
			}
		}
		return rate, amount, nil
	}
	return domain.BudgetRate{}, 0, domain.Problem{Code: domain.Conflict, Message: "未配置当前模型单价，无法预留执行预算。请在用量分析的「设置消费上限」中添加价格"}
}

func reserveBudget(tx domain.Transaction, job *run, d routeDecision) error {
	if d.budget == nil {
		report, err := ExecutionBudget(tx, job.turn)
		if err != nil {
			return err
		}
		d.budget = &report
	}
	if len(d.budget.Limits) == 0 {
		return nil
	}
	if d.subscription {
		return tx.ReserveBudget(job.turn, domain.BudgetRate{ProviderID: job.route.ProviderID, Model: job.route.Model, Subscription: true}, 0)
	}
	rate, amount, err := budgetQuote(*d.budget, job.route.ProviderID, job.route.Model)
	if err != nil {
		job.budgetError = err
		return nil
	}
	return tx.ReserveBudget(job.turn, rate, amount)
}
