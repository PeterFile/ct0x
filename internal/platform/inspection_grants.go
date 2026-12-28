package platform

import (
	"context"
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) inspectionUpdate(ctx context.Context, change func(domain.Transaction, *[]domain.Event) error) error {
	return s.db.Update(ctx, func(tx domain.Transaction) error {
		return change(executionTransaction{Transaction: tx, executionRoots: executionRoots{service: s}}, nil)
	})
}

func inspectionMutation(op string, id domain.ID, m domain.Mutation) domain.IdempotencyRecord {
	return domain.IdempotencyRecord{Operation: op, ScopeID: id, ActorID: domain.LocalUser, Key: m.Key, PayloadSHA256: m.PayloadSHA256}
}

type inspectionAccess struct {
	grant      domain.InspectionGrant
	project    domain.Project
	root       NodeRoot
	exclusions []domain.InspectionRoot
	member     domain.Member
	policy     domain.Policy
}

var invalidInspectionGrant = domain.Problem{Code: domain.Forbidden, Message: "巡检授权已失效，请核对项目、频道、Bot 和模型后重新授权"}

func (s *Service) inspectionAccess(r domain.Reader, g domain.InspectionGrant) (a inspectionAccess, err error) {
	if g.BotID == "" || g.MemberID == "" || g.ChannelID == "" || g.ProjectID == "" || g.ProviderID == "" || strings.TrimSpace(g.Model) == "" {
		return a, invalidInspectionGrant
	}
	if err := requireActiveScope(r, g.Scope); err != nil {
		return a, err
	}
	if g.RevokedAt != nil {
		return a, invalidInspectionGrant
	}
	a.project, err = r.Project(g.ProjectID)
	if err != nil {
		return a, err
	}
	if a.project.NodeID != s.defaultNode {
		return a, domain.Problem{Code: domain.Forbidden, Message: "只可巡检本机项目"}
	}
	if g.ID != "" && g.RootKey != a.project.RootResourceKey {
		return a, invalidInspectionGrant
	}
	if a.project.RootPath != "" {
		a.root, err = checkedNodeRoot(s.nodes[s.defaultNode].ResolveRoot, a.project.RootPath, a.project.RootResourceKey)
		if err != nil {
			return a, err
		}
		if g.ID == "" {
			if err := s.validateProjectRoot(a.project.NodeID, a.root.LocalPath); err != nil {
				return a, err
			}
		}
		a.exclusions, err = r.InspectionExclusions(a.project)
		if err != nil {
			return a, err
		}
	}
	a.member, err = r.Member(g.Scope, g.MemberID)
	if err != nil {
		return a, err
	}
	a.policy, err = policy(r, g.Scope)
	if err != nil {
		return a, err
	}
	if a.member.BotID != g.BotID || !discussionMember(a.policy, a.member) || a.member.Model != g.Model || a.member.ProviderID != g.ProviderID {
		return a, invalidInspectionGrant
	}
	a.grant = g
	return a, nil
}

func (s *Service) grantedInspection(r domain.Reader, id domain.ID) (inspectionAccess, error) {
	g, err := r.InspectionGrant(id)
	if err != nil {
		return inspectionAccess{}, err
	}
	return s.inspectionAccess(r, g)
}

func (s *Service) inspectionRoute(r domain.Reader, a inspectionAccess, id domain.ID) (domain.ExecutionRoute, error) {
	node := s.nodes[s.defaultNode]
	route, err := s.executionRoute(r, node, a.member)
	if err != nil {
		return route, err
	}
	if route.AccountID != "" {
		return route, domain.Problem{Code: domain.PreconditionFailed, Message: "当前只读巡检不支持单独配置的账号，未切换账号"}
	}
	status := s.nodeProviderStatus(node, route.ProviderID)
	if !canScheduleMemberOn(node.Transport, status, route.Model) || !routeModelSupported(status, route.Model, "") {
		return route, domain.Problem{Code: domain.PreconditionFailed, Message: "Bot 的模型不可用，请核对登录状态和模型设置"}
	}
	limited, err := s.routeUnavailable(r, route, id, now(), true)
	if err != nil {
		return route, err
	}
	if limited {
		return route, domain.Problem{Code: domain.Conflict, Message: "当前账号不可用或额度不足，请核对账号或等待额度重置"}
	}
	return route, nil
}

func (s *Service) inspectionBudget(r domain.Reader, a inspectionAccess, turn domain.Turn) (quote directQuote, err error) {
	if s.cfg.InspectionModel == nil {
		return quote, domain.Problem{Code: domain.Unavailable, Message: "未连接只读巡检模型"}
	}
	route, err := s.inspectionRoute(r, a, turn.ID)
	if err != nil {
		return quote, err
	}
	if gateway, ok := s.cfg.InspectionModel.(interface{ InspectionAvailable(string, string) error }); ok {
		if err := gateway.InspectionAvailable(route.ProviderID, route.Model); err != nil {
			return quote, err
		}
	}
	report, err := ExecutionBudget(r, turn)
	if err != nil {
		return quote, err
	}
	quote.revision = report.Revision
	if len(report.Limits) == 0 {
		return quote, domain.Problem{Code: domain.Conflict, Message: "请先在工作区用量中设置工作区、项目或成员预算"}
	}
	if p, ok := modelPolicy(report.Selections, a.member.ID, route.ProviderID); ok {
		found := false
		for _, option := range p.Options {
			if option.Model != route.Model {
				continue
			}
			found = true
			if option.Subscription {
				q, err := s.quotaSnapshot(r, route.ProviderID, "", 0)
				if err != nil {
					return quote, err
				}
				if !s.registeredSpec(route.ProviderID).Capabilities.SubscriptionModels || !subscriptionAvailable(q, now()) {
					return quote, domain.Problem{Code: domain.Conflict, Message: "无法确认所选模型的订阅额度，未发起巡检"}
				}
				quote.rate = domain.BudgetRate{ProviderID: route.ProviderID, Model: route.Model, Subscription: true}
				return quote, nil
			}
		}
		if !found {
			return quote, domain.Problem{Code: domain.Conflict, Message: "巡检模型不在成员允许的候选模型中，请核对预算设置"}
		}
	}
	quote.rate, quote.amount, err = budgetQuote(report, route.ProviderID, route.Model)
	return quote, err
}

func inspectionReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "巡检超时，请稍后重试"
	}
	if errors.Is(err, context.Canceled) {
		return "巡检已中止"
	}
	if errors.Is(err, archivedScope) {
		return archivedScope.Message
	}
	var problem domain.Problem
	if errors.As(err, &problem) && problem.Message != "" {
		return inspectionText(problem.Message, 160)
	}
	if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
		return invalidInspectionGrant.Message
	}
	return "巡检未完成，请核对项目授权、模型和预算"
}

func (s *Service) InspectionGrants(ctx context.Context) ([]domain.InspectionGrant, error) {
	return view(ctx, s, func(r domain.Reader) ([]domain.InspectionGrant, error) {
		grants, err := r.InspectionGrants()
		if err != nil {
			return nil, err
		}
		for i, g := range grants {
			a, err := s.inspectionAccess(r, g)
			if err == nil {
				_, err = s.inspectionBudget(r, a, domain.Turn{Scope: g.Scope, MemberID: g.MemberID, CreatedAt: now()})
			}
			if err != nil {
				grants[i].Unavailable = inspectionReason(err)
			}
		}
		return grants, nil
	})
}

func (s *Service) GrantInspection(ctx context.Context, target domain.InspectionTarget, m domain.Mutation) (domain.InspectionGrant, error) {
	record := inspectionMutation("grant_inspection", target.ChannelID, m)
	id, err := commitWith(ctx, s.inspectionUpdate, record, nil, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		a, err := s.inspectionAccess(tx, domain.InspectionGrant{InspectionTarget: target})
		if err != nil {
			return "", err
		}
		g := domain.InspectionGrant{ID: newID(), InspectionTarget: target, CreatedAt: now(), RootKey: a.project.RootResourceKey}
		err = tx.InsertInspectionGrant(g)
		if errors.Is(err, domain.Conflict) {
			return "", domain.Problem{Code: domain.Conflict, Message: "此 Bot 已获该项目授权，变更前请先撤销原授权"}
		}
		return g.ID, err
	})
	if err != nil {
		return domain.InspectionGrant{}, err
	}
	return view(ctx, s, func(r domain.Reader) (domain.InspectionGrant, error) {
		a, err := s.grantedInspection(r, id)
		return a.grant, err
	})
}

func (s *Service) RevokeInspection(ctx context.Context, id domain.ID, m domain.Mutation) (domain.InspectionGrant, error) {
	record := inspectionMutation("revoke_inspection", id, m)
	_, err := commitWith(ctx, s.inspectionUpdate, record, nil, func(tx domain.Transaction, _ *[]domain.Event) (domain.ID, error) {
		g, err := tx.InspectionGrant(id)
		if err != nil || g.RevokedAt != nil {
			return id, err
		}
		return id, tx.RevokeInspection(id, now())
	})
	if err != nil {
		return domain.InspectionGrant{}, err
	}
	if v, ok := s.inspectionCancels.Load(id); ok {
		v.(*activeInspection).cancel()
	}
	return view(ctx, s, func(r domain.Reader) (domain.InspectionGrant, error) { return r.InspectionGrant(id) })
}

func (s *Service) Inspections(ctx context.Context, project domain.ID, q domain.PageQuery) (domain.Page[domain.Inspection], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Inspection], error) {
		return r.Inspections(project, q)
	})
}
