package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

type accountAdmission struct {
	primary   map[string]bool
	ready     map[domain.ID]string
	available map[string]bool
}

func (s *Service) assignedStatus(node *executionNode, providerID string, policy domain.AccountPolicy) domain.ProviderStatus {
	status := s.nodeProviderStatus(node, providerID)
	if policy.AccountID == "" {
		return status
	}
	accounts := s.accountDefaults.Load()
	if node.ID != s.defaultNode || accounts == nil || accounts.ready[policy.AccountID] != providerID {
		return domain.ProviderStatus{}
	}
	status.Account = domain.AccountNotRequired
	return status
}

func (s *Service) checkAccountSelection(ctx context.Context, policy *domain.AccountPolicy) *domain.AccountPolicy {
	if policy == nil || policy.AccountID == "" {
		return policy
	}
	checked := *policy
	account, err := view(ctx, s, func(r domain.Reader) (domain.ProviderAccount, error) { return r.ProviderAccount(policy.AccountID) })
	if err != nil || account.Paused || policy.AuthRevision != 0 && policy.AuthRevision != account.AuthRevision || !s.accountStatus(ctx, account).AuthPresent {
		checked.AuthRevision = -1
	} else {
		checked.AuthRevision = account.AuthRevision
	}
	return &checked
}

func resolveAssignment(r domain.Reader, providerID string, current domain.AccountPolicy, change *domain.AccountPolicy) (domain.AccountPolicy, error) {
	if change != nil {
		current = *change
	}
	if current.AccountID == "" {
		return domain.AccountPolicy{}, nil
	}
	account, err := r.ProviderAccount(current.AccountID)
	if err != nil {
		return domain.AccountPolicy{}, err
	}
	if account.ProviderID != providerID {
		return domain.AccountPolicy{}, domain.Problem{Code: domain.Invalid, Message: "账号与所选 Agent 不匹配，请重新选择账号"}
	}
	if account.Paused || change != nil && account.AuthRevision != change.AuthRevision {
		return domain.AccountPolicy{}, domain.Problem{Code: domain.PreconditionFailed, Message: "账号已暂停、未登录或认证已更新，请重新选择"}
	}
	return domain.AccountPolicy{AccountID: account.ID}, nil
}
