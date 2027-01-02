package platform

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
)

func (s *Service) Routing(ctx context.Context) (domain.RoutingReport, error) {
	items, err := view(ctx, s, domain.Reader.RoutingMembers)
	return domain.RoutingReport{Items: items}, err
}

func (s *Service) SaveRouting(ctx context.Context, policy domain.RoutingPolicy, m domain.Mutation) (domain.RoutingReport, error) {
	if policy.MemberID == "" || len(policy.Accounts) > 16 || len(policy.Providers) > 16 ||
		policy.AutoAccount != (len(policy.Accounts) > 0) || policy.AutoProvider != (len(policy.Providers) > 0) {
		return domain.RoutingReport{}, domain.Problem{Code: domain.Invalid, Message: "请为启用的切换策略选择一到十六个备用账号"}
	}
	accounts := slices.Clone(policy.Accounts)
	for _, p := range policy.Providers {
		accounts = append(accounts, p.AccountID)
	}
	verified := make(map[domain.ID]int64, len(accounts))
	for _, id := range accounts {
		if id == "" || verified[id] != 0 {
			return domain.RoutingReport{}, domain.Problem{Code: domain.Invalid, Message: "备用账号不能为空或重复"}
		}
		checked := s.checkAccountSelection(ctx, &domain.AccountPolicy{AccountID: id})
		verified[id] = checked.AuthRevision
	}
	_, err := mutate(ctx, s, "save_routing", domain.LocalUser, policy.MemberID, m, func(tx domain.Transaction, events *[]domain.Event) (struct{}, error) {
		members, err := tx.RoutingMembers()
		if err != nil {
			return struct{}{}, err
		}
		index := slices.IndexFunc(members, func(v domain.RoutingMember) bool { return v.MemberID == policy.MemberID })
		if index < 0 {
			return struct{}{}, domain.NotFound
		}
		owner := members[index]
		if owner.Revision != policy.Revision {
			return struct{}{}, domain.Problem{Code: domain.PreconditionFailed, Message: "备用顺序已更新，请刷新后重试"}
		}
		for i, id := range accounts {
			a, err := tx.ProviderAccount(id)
			if err != nil {
				return struct{}{}, err
			}
			if a.Paused || a.AuthRevision != verified[id] {
				return struct{}{}, domain.Problem{Code: domain.PreconditionFailed, Message: "备用账号已暂停、未登录或认证已更新，请重新选择"}
			}
			if i < len(policy.Accounts) {
				if a.ProviderID != owner.ProviderID || a.ID == owner.AccountID {
					return struct{}{}, domain.Problem{Code: domain.Invalid, Message: "请选择当前服务商下其他可用的账号"}
				}
				continue
			}
			p := policy.Providers[i-len(policy.Accounts)]
			if p.ProviderID == owner.ProviderID || p.ProviderID != a.ProviderID || !routeModelSupported(s.providerStatus(p.ProviderID), p.Model, p.ThinkingLevel) {
				return struct{}{}, domain.Problem{Code: domain.Invalid, Message: "备用服务商、账号、模型或推理等级不匹配"}
			}
		}
		policy.Revision++
		cfg := domain.RoutingConfig{Policy: policy, Source: owner.ProviderID, AuthRevisions: verified}
		emit(events, domain.EventMember, owner.Scope, owner.MemberID)
		return struct{}{}, tx.SaveRouting(cfg)
	})
	if err != nil {
		return domain.RoutingReport{}, err
	}
	return s.Routing(ctx)
}

func inheritedModel(status domain.ProviderStatus) string {
	var resolved, id string
	if m := status.Connection.ResolvedModel; m.Valid() {
		resolved = m.Provider + "/" + m.Model
	}
	for _, m := range status.Models {
		if !m.IsDefault && m.ID != resolved {
			continue
		}
		if m.IsHidden || id != "" || resolved != "" && m.ID != resolved {
			return ""
		}
		id = m.ID
	}
	return id
}

func routeModelSupported(status domain.ProviderStatus, model, level string) bool {
	if model == "" && level != "" {
		model = inheritedModel(status)
	}
	if status.Install != domain.InstallPresent || len(model) > 513 || len(level) > 48 || strings.HasPrefix(model, "-") ||
		strings.ContainsAny(model, "?#@") || strings.IndexFunc(model+level, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return false
	}
	if model == "" {
		return level == ""
	}
	for _, m := range status.Models {
		if m.ID == model && !m.IsHidden {
			return level == "" || slices.Contains(m.ThinkingLevels, level)
		}
	}
	return len(status.Models) == 0 && level == ""
}
