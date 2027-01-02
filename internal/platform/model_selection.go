package platform

import (
	"slices"
	"time"

	"agentworkspace/internal/domain"
)

func modelPolicy(options []domain.ModelSelection, member domain.ID, provider string) (domain.ModelSelection, bool) {
	for _, item := range options {
		if item.MemberID == member && item.ProviderID == provider {
			return item, true
		}
	}
	return domain.ModelSelection{}, false
}

func (s *Service) checkSelections(r domain.Reader, c, previous domain.BudgetConfig) error {
	if len(c.Selections) > 256 {
		return domain.Invalid
	}
	members, err := r.RoutingMembers()
	if err != nil {
		return err
	}
	for i, policy := range c.Selections {
		if policy.Strategy != domain.QualityFirst && policy.Strategy != domain.CostFirst || len(policy.Options) < 1 || len(policy.Options) > 16 {
			return domain.Invalid
		}
		if _, exists := modelPolicy(c.Selections[:i], policy.MemberID, policy.ProviderID); exists {
			return domain.Invalid
		}
		if prior, exists := modelPolicy(previous.Selections, policy.MemberID, policy.ProviderID); exists && prior.Strategy == policy.Strategy && slices.Equal(prior.Options, policy.Options) {
			continue
		}
		idx := slices.IndexFunc(members, func(m domain.RoutingMember) bool { return m.MemberID == policy.MemberID })
		if idx < 0 {
			return domain.NotFound
		}
		m := members[idx]
		if policy.ProviderID != m.ProviderID && (!m.AutoProvider || !slices.ContainsFunc(m.Providers, func(v domain.BackupProvider) bool { return v.ProviderID == policy.ProviderID })) {
			return domain.Problem{Code: domain.Invalid, Message: "请选择成员当前使用或已允许的备用服务商"}
		}
		status := s.providerStatus(policy.ProviderID)
		seen := map[string]bool{}
		for _, candidate := range policy.Options {
			if seen[candidate.Model] || !knownModel(status, candidate.Model, "") {
				return domain.Problem{Code: domain.Invalid, Message: "候选模型必须来自当前可用列表，且不能重复"}
			}
			seen[candidate.Model] = true
			if candidate.Subscription {
				if !s.registeredSpec(policy.ProviderID).Capabilities.SubscriptionModels {
					return domain.Problem{Code: domain.Invalid, Message: "此服务商无法确认订阅额度"}
				}
			} else if _, err := EstimateBudget(domain.BudgetReport{Rates: c.Rates}, policy.ProviderID, candidate.Model); err != nil {
				return err
			}
		}
	}
	return nil
}

func knownModel(status domain.ProviderStatus, model, level string) bool {
	if model == "" || !routeModelSupported(status, model, level) {
		return false
	}
	if len(status.Models) > 0 {
		return true
	}
	return status.Capabilities.ConnectionConfig && slices.ContainsFunc(status.Connection.Candidates, func(m domain.ModelCandidate) bool {
		return m.Provider+"/"+m.Model == model
	})
}

func subscriptionAvailable(q domain.AccountQuota, at time.Time) bool {
	if !q.Fresh(at) || q.OrdinaryUsageAllowed != nil && !*q.OrdinaryUsageAllowed {
		return false
	}
	found := false
	for _, w := range q.Windows {
		if w.Key != "five_hour" && w.Key != "seven_day" {
			continue
		}
		if w.UsedPercent >= 100 || w.ResetsAt != nil && !at.Before(*w.ResetsAt) {
			return false
		}
		found = true
	}
	return found
}

func chooseModel(policy domain.ModelSelection, report domain.BudgetReport, status domain.ProviderStatus, level string, subscription bool) (domain.BudgetRate, error) {
	var selected domain.BudgetRate
	var best int64
	for _, option := range policy.Options {
		if !knownModel(status, option.Model, level) {
			continue
		}
		if option.Subscription {
			if subscription {
				return domain.BudgetRate{ProviderID: policy.ProviderID, Model: option.Model, Subscription: true}, nil
			}
			continue
		}
		rate, amount, err := budgetQuote(report, policy.ProviderID, option.Model)
		if err == nil && amount > 0 && (selected.Model == "" || policy.Strategy == domain.CostFirst && amount < best) {
			selected, best = rate, amount
		}
	}
	if selected.Model == "" {
		return selected, domain.Problem{Code: domain.Conflict, Message: "没有可用的候选模型。请检查剩余预算、模型价格、推理等级和订阅额度"}
	}
	return selected, nil
}

func (s *Service) applyModelPolicy(r domain.Reader, node *executionNode, w domain.Wakeup, at time.Time, d routeDecision, report domain.BudgetReport) (routeDecision, error) {
	policy, enabled := modelPolicy(report.Selections, w.MemberID, d.route.ProviderID)
	if !enabled {
		d.blocked = s.checkRouteThinking(node, d.route)
		return d, nil
	}
	subscription := false
	if s.registeredSpec(d.route.ProviderID).Capabilities.SubscriptionModels {
		q, err := s.quotaSnapshot(r, d.route.ProviderID, d.route.AccountID, d.route.AccountRevision)
		if err != nil {
			return d, err
		}
		subscription = subscriptionAvailable(q, at)
	}
	rate, err := chooseModel(policy, report, s.nodeProviderStatus(node, d.route.ProviderID), d.route.ThinkingLevel, subscription)
	if err != nil {
		d.blocked = err
		return d, nil
	}
	d.route.Model = rate.Model
	d.subscription = rate.Subscription
	if d.reason != "" {
		d.reason += "，"
	}
	d.reason += "按预算使用 " + rate.Model
	return d, nil
}
