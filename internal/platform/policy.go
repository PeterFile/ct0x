package platform

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func usableGrant(g domain.WorkspaceGrant, member domain.ID, write bool) bool {
	return g.MemberID == member && g.Status == domain.GrantActive && (!write || g.GrantInput.Scope == domain.ReadWrite)
}

func workspaceGrants(r domain.Reader, scope domain.Scope, member domain.ID, write bool) ([]domain.WorkspaceGrant, error) {
	var grants []domain.WorkspaceGrant
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Grants(scope, q)
		if err != nil {
			return nil, err
		}
		for _, grant := range page.Items {
			if usableGrant(grant, member, write) {
				grants = append(grants, grant)
			}
		}
		if page.NextCursor == "" {
			return grants, nil
		}
		q.Before = page.NextCursor
	}
}

func policyWriteAllowed(p domain.Policy, member domain.ID, grants []domain.ID) bool {
	if p.TopicWrite != nil {
		return matchesTopicGrant(p.TopicWrite, member, grants)
	}
	return p.Enabled && p.Tier == domain.AuthorizedWrite && p.AllowWorkspaceChanges
}

func directoryPrecondition(reason string) error {
	if reason == "" {
		return nil
	}
	return domain.Problem{Code: domain.PreconditionFailed, Message: reason}
}

func threadDirectoryRestriction(r domain.Reader, scope domain.Scope, write bool) (string, error) {
	return currentDirectoryConstraint(r, scope, domain.Task{}, write, "当前话题约束")
}

func checkDirectoryConstraints(r domain.Reader, scope domain.Scope, task domain.Task, threadWrite bool) error {
	reason, err := threadDirectoryRestriction(r, scope, threadWrite)
	if err != nil {
		return err
	}
	if reason != "" || task.ID == "" {
		return directoryPrecondition(reason)
	}
	reason, err = currentDirectoryConstraint(r, scope, task, task.WorkspaceWrite, "当前任务约束")
	if err != nil {
		return err
	}
	return directoryPrecondition(reason)
}

func matchesTopicGrant(rule *domain.TopicGrantAuthorization, member domain.ID, grants []domain.ID) bool {
	return rule != nil && rule.MemberID == member && len(grants) == 1 && rule.GrantID == grants[0]
}

func topicGrantBase(p domain.Policy) *domain.TopicGrantAuthorization {
	if p.TopicWrite != nil {
		return p.TopicWrite
	}
	return p.TopicRead
}

func topicGrantRule(p domain.Policy, op domain.PolicyOperation) *domain.TopicGrantAuthorization {
	switch op {
	case domain.ReadOnlyInvestigation:
		return p.TopicRead
	case domain.WorkspaceWrite:
		return p.TopicWrite
	default:
		return nil
	}
}

func readPreparationAllowed(p domain.Policy) bool {
	return p.Enabled && p.AllowPreparation && p.Tier != domain.ChatOnly
}

func policyWorkerAllowed(p domain.Policy, member domain.ID) bool {
	return len(p.AllowedWorkerIDs) == 0 || member == p.CoordinatorMemberID || slices.Contains(p.AllowedWorkerIDs, member)
}

func validateInvestigationRule(r domain.Reader, scope domain.Scope, p domain.Policy) error {
	rule := p.Investigation
	if rule == nil {
		return nil
	}
	if rule.MemberID == "" || len(rule.Keywords) == 0 || len(rule.Keywords) > 16 || len(rule.ReadGrantIDs) > 16 {
		return domain.Invalid
	}
	for _, keyword := range rule.Keywords {
		if strings.TrimSpace(keyword) == "" || utf8.RuneCountInString(keyword) > 128 {
			return domain.Invalid
		}
	}
	worker, err := r.Member(scope, rule.MemberID)
	if err != nil {
		return err
	}
	if worker.TaskID != "" || (worker.ThreadID != "" && worker.ThreadID != scope.ThreadID) ||
		(readPreparationAllowed(p) && (worker.Status != domain.MemberActive || !policyWorkerAllowed(p, worker.ID))) {
		return domain.Forbidden
	}
	for i, id := range rule.ReadGrantIDs {
		if id == "" || slices.Contains(rule.ReadGrantIDs[:i], id) {
			return domain.Invalid
		}
		g, err := r.Grant(scope, id)
		if err != nil {
			return err
		}
		if g.MemberID != worker.ID || (readPreparationAllowed(p) && !usableGrant(g, worker.ID, false)) {
			return domain.Forbidden
		}
	}
	return nil
}

func assessPolicy(r domain.Reader, scope domain.Scope, p domain.Policy, op domain.PolicyOperation, recipients []domain.ID, directoryBlock string, target *routedDirectory) (domain.PolicyPreview, []domain.Member, error) {
	out := domain.PolicyPreview{PolicyRevision: p.Revision, GrantIDs: []domain.ID{}}
	if directoryBlock != "" {
		out.Reason = directoryBlock
		return out, nil, nil
	}
	preferred := p.CoordinatorMemberID
	if rule := topicGrantRule(p, op); rule != nil {
		preferred = rule.MemberID
	}
	workers, err := selectWorkers(r, scope, p, recipients, preferred)
	if err != nil {
		return out, nil, err
	}
	if len(workers) != 1 {
		out.Reason = "需要确定一位合适的执行成员"
		return out, workers, nil
	}
	out.MemberID = workers[0].ID
	switch op {
	case domain.TextWork:
		if !p.Enabled || !p.AllowPreparation || !p.AllowAutoText {
			out.Reason = "当前策略未允许自动开展文字工作"
		}
	case domain.ReadOnlyInvestigation, domain.WorkspaceWrite:
		out.GrantIDs, out.Reason, err = policyGrants(r, scope, p, op, out.MemberID, target)
		if err != nil {
			return out, workers, err
		}
	}
	if out.Reason == "" && scope.ThreadID != "" {
		active, err := r.ActiveTopicTasks(scope)
		if err != nil {
			return out, workers, err
		}
		if len(active) >= admissionLimit(p) {
			out.Reason = "当前话题已达到任务准入上限"
		}
	}
	out.Eligible = out.Reason == ""
	if !out.Eligible {
		out.GrantIDs = []domain.ID{}
	}
	return out, workers, nil
}

func policyGrants(r domain.Reader, scope domain.Scope, p domain.Policy, op domain.PolicyOperation, member domain.ID, target *routedDirectory) ([]domain.ID, string, error) {
	write := op == domain.WorkspaceWrite
	allowed := readPreparationAllowed(p)
	if write {
		allowed = policyWriteAllowed(p, member, nil)
	}
	if rule := topicGrantRule(p, op); rule != nil {
		if rule.MemberID == member {
			if err := topicGrantSourceCurrent(r, p, op); errors.Is(err, domain.PreconditionFailed) {
				return nil, "话题授权的原始请求已失效", nil
			} else if err != nil {
				return nil, "", err
			}
			g, err := r.Grant(scope, rule.GrantID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return nil, "", err
			}
			if usableGrant(g, member, write) && (target == nil || target.matches(g)) {
				return []domain.ID{g.ID}, "", nil
			}
		}
		return nil, "话题授权指定的成员或目录不可用", nil
	}
	if !allowed {
		return nil, "当前策略未允许该工作区操作", nil
	}
	if target == nil {
		return nil, "请在消息中说明本次工作的具体目录", nil
	}
	if !target.projectBound {
		return nil, "请明确选择位于项目目录之外的已授权目录", nil
	}
	grants, err := workspaceGrants(r, scope, member, write)
	if err != nil {
		return nil, "", err
	}
	matched := slices.DeleteFunc(grants, func(g domain.WorkspaceGrant) bool { return !target.matches(g) })
	if len(matched) == 1 {
		return []domain.ID{matched[0].ID}, "", nil
	}
	if len(matched) == 0 {
		return nil, "执行成员没有本次请求所指目录的有效授权", nil
	}
	return nil, "请确认本次工作的授权目录", nil
}

func validatePolicyScope(r domain.Reader, scope domain.Scope) error {
	if scope.ThreadID != "" {
		_, err := r.Thread(scope, scope.ThreadID)
		return err
	}
	return nil
}

func (s *Service) PreviewPolicy(ctx context.Context, scope domain.Scope, in domain.PolicyPreviewInput) (domain.PolicyPreview, error) {
	switch in.Operation {
	case domain.TextWork, domain.ReadOnlyInvestigation, domain.WorkspaceWrite:
	default:
		return domain.PolicyPreview{}, domain.Invalid
	}
	return view(ctx, s, func(r domain.Reader) (domain.PolicyPreview, error) {
		if err := validatePolicyScope(r, scope); err != nil {
			return domain.PolicyPreview{}, err
		}
		if scope.ThreadID == "" {
			thread, err := r.ThreadByKey(scope, "channel")
			if err != nil && !errors.Is(err, domain.NotFound) {
				return domain.PolicyPreview{}, err
			}
			scope.ThreadID = thread.ID
		}
		p, err := policy(r, scope)
		if err != nil {
			return domain.PolicyPreview{}, err
		}
		var recipients []domain.ID
		if in.MemberID != "" {
			recipients = []domain.ID{in.MemberID}
		}
		var directoryBlock string
		var target *routedDirectory
		if in.Operation != domain.TextWork {
			directoryBlock, err = threadDirectoryRestriction(r, scope, in.Operation == domain.WorkspaceWrite)
			if err != nil {
				return domain.PolicyPreview{}, err
			}
			if directoryBlock == "" && topicGrantRule(p, in.Operation) == nil {
				exact, block, err := directoryTarget(r, scope, routeproposal.Workspace{Target: routeproposal.CurrentProjectRoot})
				if err != nil {
					return domain.PolicyPreview{}, err
				}
				directoryBlock = block
				if directoryBlock == "" {
					target = &exact
				}
			}
		}
		out, _, err := assessPolicy(r, scope, p, in.Operation, recipients, directoryBlock, target)
		return out, err
	})
}

func taskAuthority(r domain.Reader, scope domain.Scope, task domain.TaskDetails) (domain.Policy, error) {
	m := task.Mandate
	if m == nil {
		return domain.Policy{}, domain.Forbidden
	}
	p, err := policy(r, scope)
	if err != nil {
		return p, err
	}
	if err := mandateAuthority(r, scope, p, *m, task.WorkspaceWrite); err != nil {
		return p, err
	}
	var parent domain.Mandate
	var parentWrite bool
	if m.ParentMandateID != "" {
		parent, parentWrite, err = r.SplitParentAuthority(scope, m.ParentMandateID)
		if errors.Is(err, domain.NotFound) {
			return p, domain.PreconditionFailed
		}
		if err != nil {
			return p, err
		}
		if err := mandateAuthority(r, scope, p, parent, parentWrite); err != nil {
			return p, err
		}
	}
	if len(m.GrantIDs) > 0 {
		return p, checkDirectoryConstraints(r, scope, task.Task, task.WorkspaceWrite || parentWrite)
	}
	if len(parent.GrantIDs) > 0 {
		return p, checkDirectoryConstraints(r, scope, domain.Task{}, parentWrite)
	}
	return p, nil
}

func mandateAuthority(r domain.Reader, scope domain.Scope, p domain.Policy, m domain.Mandate, workspaceWrite bool) error {
	if m.Status != domain.MandateActive || !policyAuthorityCurrent(p, m, workspaceWrite) {
		return domain.PreconditionFailed
	}
	if m.Scope != scope {
		if m.ProjectID != scope.ProjectID || m.ChannelID != scope.ChannelID || workspaceWrite || len(m.GrantIDs) != 0 {
			return domain.PreconditionFailed
		}
		if m.AuthorityKind == domain.PolicyAuthority {
			originPolicy, err := policy(r, m.Scope)
			if err != nil {
				return err
			}
			if !policyAuthorityCurrent(originPolicy, m, false) {
				return domain.PreconditionFailed
			}
		}
	}
	source, err := authoritySourceCurrent(r, m.Scope, m.OriginMessageID)
	if err != nil || source.SourceKind != domain.SourceUser {
		return err
	}
	if len(m.GrantIDs) > 0 {
		if err := checkDirectoryRequestGrants(r, m.Scope, source, workspaceWrite, m.GrantIDs); err != nil {
			return err
		}
	}
	if m.AuthorityKind != domain.PolicyAuthority {
		return nil
	}
	op := domain.ReadOnlyInvestigation
	if workspaceWrite {
		op = domain.WorkspaceWrite
	}
	if matchesTopicGrant(topicGrantRule(p, op), m.AssigneeMemberID, m.GrantIDs) {
		return topicGrantSourceCurrent(r, p, op)
	}
	return nil
}

func topicGrantSourceCurrent(r domain.Reader, p domain.Policy, op domain.PolicyOperation) error {
	id, err := r.TopicGrantAnswer(p.Scope, p.Revision, op)
	if errors.Is(err, domain.NotFound) {
		return domain.PreconditionFailed
	}
	if err != nil {
		return err
	}
	source, err := authoritySourceCurrent(r, p.Scope, id)
	if err != nil {
		return err
	}
	rule := topicGrantRule(p, op)
	if rule == nil {
		return domain.PreconditionFailed
	}
	return checkDirectoryRequestGrants(r, p.Scope, source, op == domain.WorkspaceWrite, []domain.ID{rule.GrantID})
}

func authoritySourceCurrent(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	if id == "" {
		return domain.Message{}, nil
	}
	source, err := r.Message(scope, id)
	if err == nil && source.SourceKind == domain.SourcePolicy && source.ReplyToMessageID != "" {
		source, err = r.Message(scope, source.ReplyToMessageID)
	}
	if errors.Is(err, domain.NotFound) {
		return source, domain.PreconditionFailed
	}
	return source, err
}

func policyAuthorityCurrent(p domain.Policy, m domain.Mandate, workspaceWrite bool) bool {
	if m.AuthorityKind != domain.PolicyAuthority {
		return (!workspaceWrite && len(m.GrantIDs) == 0) || m.PolicyRevision == p.Revision
	}
	if m.PolicyRevision != p.Revision {
		return false
	}
	if workspaceWrite {
		return policyWriteAllowed(p, m.AssigneeMemberID, m.GrantIDs)
	}
	return p.Enabled || matchesTopicGrant(p.TopicRead, m.AssigneeMemberID, m.GrantIDs)
}
