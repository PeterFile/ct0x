package platform

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"agentworkspace/internal/domain"
)

type routeDecision struct {
	route        domain.ExecutionRoute
	reason       string
	blocked      error
	budget       *domain.BudgetReport
	subscription bool
	backup       bool
}

func (s *Service) backupRoutes(r domain.Reader, node *executionNode, member domain.Member, primary domain.ExecutionRoute) ([]domain.ExecutionRoute, error) {
	cfg, err := r.RoutingConfig(member.ID)
	if err != nil || node.ID != s.defaultNode || cfg.Source != member.ProviderID {
		return nil, err
	}
	var candidates []domain.ExecutionRoute
	if cfg.Policy.AutoAccount {
		for _, id := range cfg.Policy.Accounts {
			if id == primary.AccountID {
				continue
			}
			item := primary
			item.AccountID, item.AccountRevision = id, cfg.AuthRevisions[id]
			candidates = append(candidates, item)
		}
	}
	if cfg.Policy.AutoProvider {
		for _, p := range cfg.Policy.Providers {
			candidates = append(candidates, domain.ExecutionRoute{ProviderID: p.ProviderID, AccountID: p.AccountID, AccountRevision: cfg.AuthRevisions[p.AccountID], Model: p.Model, ThinkingLevel: p.ThinkingLevel})
		}
	}
	return candidates, nil
}

func (s *Service) usableRoute(r domain.Reader, node *executionNode, member domain.Member, route domain.ExecutionRoute) (domain.ProviderAccount, bool, error) {
	a, err := r.ProviderAccount(route.AccountID)
	if errors.Is(err, domain.NotFound) {
		return a, false, nil
	}
	if err != nil {
		return a, false, err
	}
	if a.Paused || a.ProviderID != route.ProviderID || route.AccountRevision != a.AuthRevision || route.AccountRevision <= 0 || domain.AccountHome(s.cfg.DataDir, a.ID) == "" {
		return a, false, nil
	}
	home := domain.AccountHome(s.cfg.DataDir, a.ID)
	if !privateAccountDir(home) || !privateAccountDir(filepath.Dir(home)) {
		return a, false, nil
	}
	spec := s.accountSpec(route.ProviderID)
	if spec == nil {
		return a, false, nil
	}
	file, statErr := os.Lstat(filepath.Join(home, spec.CredentialFile))
	if statErr != nil {
		if !spec.SystemCredentials || runtime.GOOS != "darwin" || !os.IsNotExist(statErr) {
			return a, false, nil
		}
	} else if !file.Mode().IsRegular() || file.Size() == 0 {
		return a, false, nil
	}
	status := s.assignedStatus(node, route.ProviderID, domain.AccountPolicy{AccountID: a.ID})
	if !canScheduleMemberOn(node.Transport, status, route.Model) {
		return a, false, nil
	}
	if member.ProviderID != route.ProviderID {
		prior := s.nodeProviderStatus(node, member.ProviderID)
		if !routeModelSupported(status, route.Model, route.ThinkingLevel) ||
			(len(member.Tools) > 0 || s.supportsMCPTools(prior)) && !s.supportsMCPTools(status) {
			return a, false, nil
		}
		sandboxed, err := sandboxedRoute(r, prior)
		if err != nil {
			return a, false, err
		}
		if sandboxed {
			allowed, err := sandboxedRoute(r, status)
			return a, allowed, err
		}
	}
	return a, true, nil
}

func sandboxedRoute(r domain.Reader, status domain.ProviderStatus) (bool, error) {
	if status.Capabilities.OrdinaryKernel {
		return true, nil
	}
	if status.Selection().Bound() {
		if err := mergeProviderSnapshots(r, &status); err != nil {
			return false, err
		}
	}
	return status.TrustObservedAt != nil && status.Trust.Sandboxed(), nil
}

func (s *Service) routeUnavailable(r domain.Reader, route domain.ExecutionRoute, wake domain.ID, at time.Time, backup bool) (bool, error) {
	quota, err := s.quotaSnapshot(r, route.ProviderID, route.AccountID, route.AccountRevision)
	if err != nil {
		return false, err
	}
	if backup && quota.Status == "login" && !at.Before(quota.CheckedAt) && at.Sub(quota.CheckedAt) < 10*time.Minute {
		return true, nil
	}
	fresh := quota.Fresh(at)
	if fresh {
		if quota.OrdinaryUsageAllowed != nil && !*quota.OrdinaryUsageAllowed {
			return true, nil
		}
		for _, w := range quota.Windows {
			if (w.Key == "five_hour" || w.Key == "seven_day" || w.Key == "primary" || w.Key == "secondary") && w.UsedPercent >= 100 && (w.ResetsAt == nil || at.Before(*w.ResetsAt)) {
				return true, nil
			}
		}
	}
	limits, err := r.RouteLimits(route, wake)
	if err != nil {
		return false, err
	}
	for _, l := range limits {
		if l.SameWakeup {
			return true, nil
		}
		if l.ResetsAt != nil {
			if at.Before(*l.ResetsAt) {
				return true, nil
			}
			continue
		}
		if fresh && quota.UpdatedAt.After(l.ObservedAt) && l.Outcome == domain.ModelQuotaExhausted && quota.OrdinaryUsageAllowed != nil && *quota.OrdinaryUsageAllowed {
			continue
		}
		if at.Before(l.ObservedAt.Add(10 * time.Minute)) {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) checkRouteThinking(node *executionNode, route domain.ExecutionRoute) error {
	if route.ThinkingLevel == "" {
		return nil
	}
	status := s.nodeProviderStatus(node, route.ProviderID)
	if len(status.Models) == 0 && (route.Model != "" || status.Transport == "acp") {
		return nil
	}
	if !routeModelSupported(status, route.Model, route.ThinkingLevel) {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "模型或推理等级已不可用，请重新选择。"}
	}
	return nil
}

func (s *Service) selectRoute(r domain.Reader, node *executionNode, member domain.Member, w domain.Wakeup, at time.Time) (routeDecision, error) {
	primary, err := s.executionRoute(r, node, member)
	d := routeDecision{route: primary}
	if err != nil {
		return d, err
	}
	if node.ID != s.defaultNode {
		d.blocked = s.checkRouteThinking(node, primary)
		return d, nil
	}
	report, err := ExecutionBudget(r, domain.Turn{Scope: w.Scope, MemberID: w.MemberID, TaskID: w.TaskID, CreatedAt: at})
	if err != nil {
		return d, err
	}
	d.budget = &report
	unavailable, err := s.routeUnavailable(r, primary, w.ID, at, false)
	if err != nil {
		return d, err
	}
	if !unavailable {
		return s.applyModelPolicy(r, node, w, at, d, report)
	}
	candidates, err := s.backupRoutes(r, node, member, primary)
	if err != nil {
		return d, err
	}
	d.blocked = domain.Problem{Code: domain.Conflict, Message: "当前账号额度不足，没有可用的备用账号或服务商。请等待重置或调整账号设置"}
	if len(candidates) == 0 {
		return d, nil
	}

	for _, route := range candidates {
		account, ok, err := s.usableRoute(r, node, member, route)
		if err != nil {
			return d, err
		}
		if !ok {
			continue
		}
		unavailable, err := s.routeUnavailable(r, route, w.ID, at, true)
		if err != nil {
			return d, err
		}
		if unavailable {
			continue
		}
		choice := routeDecision{route: route, backup: true, budget: &report, reason: "主账号受限，本轮选定 " + route.ProviderID + " 的备用账号「" + account.Label + "」"}
		choice, err = s.applyModelPolicy(r, node, w, at, choice, report)
		if err != nil {
			return d, err
		}
		if choice.blocked != nil {
			d.blocked = choice.blocked
			continue
		}
		if len(report.Limits) > 0 && !choice.subscription {
			if _, err := EstimateBudget(report, route.ProviderID, choice.route.Model); err != nil {
				d.blocked = err
				continue
			}
		}
		d = choice
		break
	}
	return d, nil
}

func (s *Service) compactionRoute(r domain.Reader, node *executionNode, member domain.Member, session domain.Session) (domain.ExecutionRoute, error) {
	if err := s.checkRouteThinking(node, session.Route); err != nil {
		return domain.ExecutionRoute{}, err
	}
	if session.TaskID != "" {
		task, err := r.Task(session.Scope, session.TaskID)
		if err != nil {
			return domain.ExecutionRoute{}, err
		}
		if task.Assignment != nil && task.Assignment.MemberID == member.ID {
			x, err := r.CurrentExecutorSwitch(task.Assignment.ID)
			if err != nil {
				return domain.ExecutionRoute{}, err
			}
			if x.Status == domain.SwitchApplied && sessionMatchesRoute(session, x.Route()) {
				if !x.Matches(task) {
					return domain.ExecutionRoute{}, staleExecutorSwitch
				}
				return x.Route(), s.checkExecutorBinding(r, node, member, &x)
			}
		}
	}
	primary, err := s.executionRoute(r, node, member)
	if err != nil || sessionMatchesRoute(session, primary) {
		return primary, err
	}
	config, err := r.BudgetConfig()
	if err != nil {
		return primary, err
	}
	match := func(route domain.ExecutionRoute) bool {
		if sessionMatchesRoute(session, route) {
			return true
		}
		policy, ok := modelPolicy(config.Selections, member.ID, route.ProviderID)
		if !ok || node.ID != s.defaultNode {
			return false
		}
		route.Model = session.Route.Model
		if !sessionMatchesRoute(session, route) || !knownModel(s.nodeProviderStatus(node, route.ProviderID), route.Model, route.ThinkingLevel) {
			return false
		}
		for _, option := range policy.Options {
			if option.Model == route.Model {
				return true
			}
		}
		return false
	}
	if match(primary) {
		return session.Route, nil
	}
	routes, err := s.backupRoutes(r, node, member, primary)
	if err != nil {
		return primary, err
	}
	for _, route := range routes {
		if !match(route) {
			continue
		}
		_, ok, err := s.usableRoute(r, node, member, route)
		if err != nil {
			return primary, err
		}
		if ok {
			return session.Route, nil
		}
	}
	return primary, domain.PreconditionFailed
}

func (s *Service) finishRoute(tx domain.Transaction, job run, t domain.Turn, receipt domain.ExecutionReceipt, canRetry bool) (bool, error) {
	if job.node == nil || job.node.ID != s.defaultNode || receipt.Provider == nil || !receipt.Provider.Outcome.Exhausted() ||
		(receipt.State != domain.RunFailed && receipt.State != domain.RunNotStarted) ||
		(receipt.Provider.Selection.ID != "" && receipt.Provider.Selection.ID != job.route.ProviderID) {
		return false, nil
	}
	if err := tx.RecordRouteLimit(job.route, job.wakeup.ID, domain.RouteLimit{Outcome: receipt.Provider.Outcome, ObservedAt: t.UpdatedAt, ResetsAt: receipt.Provider.ResetsAt}); err != nil {
		return false, err
	}
	if !canRetry || receipt.AcceptedAt != nil || receipt.Usage != nil || receipt.FirstCallUsage != nil || receipt.Accounting != nil || len(receipt.UsageCalls) != 0 ||
		len(receipt.Tools) > 0 || receipt.ToolsCropped || len(receipt.Phases) > 0 || receipt.PhasesCropped || t.ReplyMessageID != "" {
		return false, nil
	}
	d, err := s.selectRoute(tx, job.node, job.configuredMember(), job.wakeup, t.UpdatedAt)
	if err != nil {
		return false, err
	}
	return d.blocked == nil && d.reason != "" && d.route != job.route, nil
}

func (job run) configuredMember() domain.Member {
	if job.configured != nil {
		return *job.configured
	}
	return job.member
}
