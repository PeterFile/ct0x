package platform

import "agentworkspace/internal/domain"

func (s *Service) executionRoute(r domain.Reader, node *executionNode, member domain.Member) (domain.ExecutionRoute, error) {
	route := domain.ExecutionRoute{ProviderID: member.ProviderID, Model: member.Model, ThinkingLevel: member.ThinkingLevel}
	return s.resolveExecutionRoute(r, node, route, member.AssignedAccount.AccountID)
}

func (s *Service) resolveExecutionRoute(r domain.Reader, node *executionNode, route domain.ExecutionRoute, selected domain.ID) (domain.ExecutionRoute, error) {
	if selected != "" {
		account, err := r.ProviderAccount(selected)
		if err != nil {
			return route, err
		}
		if node.ID != s.defaultNode || account.ProviderID != route.ProviderID || s.accountSpec(route.ProviderID) == nil || account.Paused || account.AuthRevision <= 0 || domain.AccountHome(s.cfg.DataDir, selected) == "" {
			return route, domain.PreconditionFailed
		}
		route.AccountID, route.AccountRevision = selected, account.AuthRevision
		return route, nil
	}
	if node.ID != s.defaultNode {
		return route, nil
	}
	accounts, err := r.ProviderAccounts()
	if err != nil {
		return route, err
	}
	for _, account := range accounts {
		if account.ProviderID == route.ProviderID && account.Default {
			if s.accountSpec(route.ProviderID) == nil || account.Paused || account.AuthRevision <= 0 || domain.AccountHome(s.cfg.DataDir, account.ID) == "" {
				return route, domain.PreconditionFailed
			}
			route.AccountID, route.AccountRevision = account.ID, account.AuthRevision
			break
		}
	}
	return route, nil
}

func sessionMatchesRoute(session domain.Session, route domain.ExecutionRoute) bool {
	if session.Route.ProviderID == "" {
		return session.ProviderID == route.ProviderID && route.AccountID == ""
	}
	return session.ProviderID == route.ProviderID && session.Route == route
}

func (s *Service) bindRoute(req *domain.RunRequest, route domain.ExecutionRoute) {
	req.ProviderID, req.Model, req.ThinkingLevel = route.ProviderID, route.Model, route.ThinkingLevel
	req.AccountID, req.AccountRevision = route.AccountID, route.AccountRevision
	req.AccountHome = domain.AccountHome(s.cfg.DataDir, route.AccountID)
}

func (s *Service) localAdmission(status domain.ProviderStatus) domain.ProviderStatus {
	if defaults := s.accountDefaults.Load(); defaults != nil && defaults.primary[status.ID] {
		status.Account = domain.AccountNotRequired
	}
	return status
}
