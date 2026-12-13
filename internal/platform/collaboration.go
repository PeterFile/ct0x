package platform

import (
	"context"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

const (
	delegationPrefix       = "delegation:"
	delegationReportPrefix = "delegation_report:"
)

func isDelegationWake(reason string) bool {
	return strings.HasPrefix(reason, delegationPrefix) || strings.HasPrefix(reason, delegationReportPrefix)
}

func usesTaskLocalContext(reason string) bool {
	return isDelegationWake(reason) || strings.HasPrefix(reason, verifierPrefix)
}

func maxDelegationDepth(p domain.Policy) int {
	return min(2, max(1, p.MaxInviteHops))
}

func (s *Service) Delegations(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.WorkDelegation], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.WorkDelegation], error) {
		if _, err := r.Task(scope, id); err != nil {
			return domain.Page[domain.WorkDelegation]{}, err
		}
		return r.Delegations(scope, id, q)
	})
}

func (s *Service) WorkReport(ctx context.Context, scope domain.Scope, task, report domain.ID) (domain.WorkReport, error) {
	return view(ctx, s, func(r domain.Reader) (domain.WorkReport, error) {
		return r.WorkReport(scope, task, report)
	})
}

func (s *Service) WorkReports(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.WorkReport], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.WorkReport], error) {
		if _, err := r.Task(scope, id); err != nil {
			return domain.Page[domain.WorkReport]{}, err
		}
		return r.WorkReports(scope, id, q)
	})
}

func (s *Service) DelegateWork(ctx context.Context, scope domain.Scope, id domain.ID, in domain.DelegationInput, m domain.Mutation) (domain.WorkDelegation, error) {
	return mutateScope(ctx, s, "delegate:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.WorkDelegation, error) {
		a, err := localCollaboration(tx, scope, id)
		if err != nil {
			return domain.WorkDelegation{}, err
		}
		return s.delegateWork(tx, events, a, domain.LocalUser, in)
	})
}

func (s *Service) HandbackWork(ctx context.Context, scope domain.Scope, id domain.ID, in domain.HandbackInput, m domain.Mutation) (domain.WorkReport, error) {
	return mutateScope(ctx, s, "handback:"+string(id), domain.LocalUser, scope, m, func(tx domain.Transaction, events *[]domain.Event) (domain.WorkReport, error) {
		a, err := localCollaboration(tx, scope, id)
		if err != nil {
			return domain.WorkReport{}, err
		}
		return handbackWork(tx, events, a, domain.LocalUser, "", in)
	})
}

func localCollaboration(r domain.Reader, scope domain.Scope, id domain.ID) (a access, err error) {
	a.task, err = r.Task(scope, id)
	if err != nil {
		return a, err
	}
	t := a.task
	if (t.Status != domain.TaskOpen && t.Status != domain.TaskSubmitted) || t.Assignment == nil || t.Mandate == nil ||
		t.Assignment.MandateID != t.Mandate.ID || t.ActiveAttemptID == "" {
		return a, domain.PreconditionFailed
	}
	a.attempt, err = r.Attempt(scope.ProjectID, t.ActiveAttemptID)
	if err != nil {
		return a, err
	}
	if a.attempt.TaskID != t.ID || a.attempt.TaskRevision != t.Revision || a.attempt.AssignmentID != t.Assignment.ID || a.attempt.TurnID == "" {
		return a, domain.PreconditionFailed
	}
	a.turn, err = r.Turn(a.attempt.TurnID)
	if err != nil {
		return a, err
	}
	if a.turn.Scope != scope || a.turn.MemberID != t.Assignment.MemberID {
		return a, domain.NotFound
	}
	if frozenExecutionState(a.attempt.State) || frozenExecutionState(a.turn.State) {
		return a, domain.Problem{Code: domain.Conflict, Message: "负责人当前执行处于待对账或取消中，完成对账前不能发起任务协作"}
	}
	a.member, err = r.Member(a.turn.Scope, a.turn.MemberID)
	if err != nil {
		return a, err
	}
	if a.member.Status != domain.MemberActive {
		return a, domain.PreconditionFailed
	}
	a.policy, err = taskAuthority(r, a.turn.Scope, t)
	return a, err
}

func preparationAllowed(p domain.Policy) bool {
	return p.Enabled && p.AllowPreparation && p.DiscussionBudget > 0
}

func (s *Service) delegationEligibility(r domain.Reader, member domain.Member, taskID domain.ID, artifacts []domain.ArtifactRef, directoryRead, directoryWrite bool) error {
	if member.Status != domain.MemberActive || (member.TaskID != "" && member.TaskID != taskID) ||
		!memberAllowsTool(member, domain.ToolHandbackWork) {
		return domain.Forbidden
	}
	if len(artifacts) > 0 && !memberAllowsTool(member, domain.ToolReadArtifact) {
		return domain.Problem{Code: domain.Forbidden, Message: "带成果版本的委派需要协作成员有读取成果权限"}
	}
	if (directoryRead || directoryWrite) && (!memberAllowsTool(member, domain.ToolReadWorkspaceFile) || !memberAllowsTool(member, domain.ToolListWorkspaceDirectory)) {
		return domain.Problem{Code: domain.Forbidden, Message: "目录委派需要协作成员有读取文件和列目录权限"}
	}
	if directoryWrite && !memberAllowsTool(member, domain.ToolEditWorkspaceFile) && !memberAllowsTool(member, domain.ToolWriteWorkspaceFile) {
		return domain.Problem{Code: domain.Forbidden, Message: "目录写委派需要协作成员有写入或编辑工作区文件权限"}
	}
	node, err := s.projectExecutionNode(r, member.ProjectID)
	if err != nil {
		return err
	}
	if !s.supportsMCPTools(s.nodeProviderStatus(node, member.ProviderID)) {
		return domain.Problem{Code: domain.Forbidden, Message: "该成员的运行器没有可用的报告回交工具通道"}
	}
	return nil
}

func (s *Service) delegateWork(tx domain.Transaction, events *[]domain.Event, a access, author domain.ID, in domain.DelegationInput) (domain.WorkDelegation, error) {
	var out domain.WorkDelegation
	if (a.delegation == nil && a.attempt.ID == "") || a.task.Status != domain.TaskOpen || in.DelegateMemberID == a.member.ID {
		return out, domain.Forbidden
	}
	if (a.attempt.ID != "" && terminatedDelegationOwnerState(a.attempt.State)) || terminatedDelegationOwnerState(a.turn.State) {
		return out, domain.Problem{Code: domain.PreconditionFailed, Message: "负责人当前执行已结束，需开始新的执行才能发起委派。"}
	}
	if strings.TrimSpace(in.Question) == "" || len(in.Question) > 4096 || (in.DirectoryRead != nil && in.DirectoryWrite != nil) {
		return out, domain.Invalid
	}
	if a.policy.ID == "" && (in.DirectoryRead != nil || in.DirectoryWrite != nil) {
		return out, domain.Problem{Code: domain.Forbidden, Message: "本次任务允许委派核验，未授权向队友开放目录"}
	}
	a.policy = delegationPolicy(a.policy, a.task)
	if !preparationAllowed(a.policy) {
		return out, domain.Forbidden
	}
	depth := 1
	var parentID domain.ID
	if a.delegation != nil {
		if a.delegation.Status != "active" {
			return out, domain.Conflict
		}
		lineage, err := delegationLineage(tx, *a.delegation)
		if err != nil {
			return out, err
		}
		depth = len(lineage) + 1
		if depth > maxDelegationDepth(a.policy) {
			return out, domain.Problem{Code: domain.Forbidden, Message: "已达到最大委派深度上限"}
		}
		if in.DelegateMemberID == lineage[0].OwnerMemberID {
			return out, domain.Problem{Code: domain.Forbidden, Message: "委派目标已在当前委派链路上，禁止循环委派"}
		}
		for _, node := range lineage {
			if in.DelegateMemberID == node.DirectDelegator() || in.DelegateMemberID == node.DelegateMemberID {
				return out, domain.Problem{Code: domain.Forbidden, Message: "委派目标已在当前委派链路上，禁止循环委派"}
			}
		}
		if err := delegationLineageReady(tx, a.task, lineage); err != nil {
			return out, err
		}
		parentID = a.delegation.ID
	}
	maxDelegations := min(4, a.policy.DiscussionBudget)
	count, err := tx.DelegationCount(a.turn.Scope, a.task.ID)
	if err != nil {
		return out, err
	}
	if count >= maxDelegations {
		return out, domain.Problem{Code: domain.Conflict, Message: "当前任务的委派预算已用尽"}
	}
	target, err := tx.Member(a.turn.Scope, in.DelegateMemberID)
	if err != nil {
		return out, err
	}
	if !policyWorkerAllowed(a.policy, target.ID) {
		return out, domain.Forbidden
	}
	if err := s.delegationEligibility(tx, target, a.task.ID, in.Artifacts, in.DirectoryRead != nil, in.DirectoryWrite != nil); err != nil {
		return out, err
	}
	if err := collaborationArtifacts(tx, a, in.Artifacts); err != nil {
		return out, err
	}
	var directoryRead *domain.DelegationDirectoryRead
	var directoryWrite *domain.DelegationDirectoryRead
	if in.DirectoryRead != nil {
		root, _, _, err := bindDelegationDirectory(tx, a, *in.DirectoryRead, false)
		if err != nil {
			return out, err
		}
		directoryRead = &root
	} else if in.DirectoryWrite != nil {
		root, _, _, err := bindDelegationDirectory(tx, a, *in.DirectoryWrite, true)
		if err != nil {
			return out, err
		}
		directoryWrite = &root
	}
	activity, reason, err := prepareRootBudgetChild(tx, events, a.turn, target.ID, rootBudgetDelegation, a.policy)
	if err != nil {
		return out, err
	}
	if reason != "" {
		return domain.WorkDelegation{TaskID: a.task.ID, Scope: a.turn.Scope, Status: "budget_exhausted", Notice: reason}, nil
	}
	notice, err := collaborationMessage(tx, events, a.turn.Scope, author, in.Question)
	if err != nil {
		return out, err
	}
	var dispatchNotice string
	if directoryWrite != nil {
		dispatchNotice = "已登记，等待当前写入结束"
	}
	out = domain.WorkDelegation{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision,
		AssignmentID: a.task.Assignment.ID, MandateID: a.task.Mandate.ID, AuthorityGeneration: a.task.Mandate.AuthorityGeneration,
		OwnerMemberID: a.task.Assignment.MemberID, ParentDelegationID: parentID, DelegatorMemberID: a.member.ID, Depth: depth,
		AuthorID: author, AuthorTurnID: a.turn.ID, AuthorAttemptID: a.attempt.ID, DelegateMemberID: target.ID, Question: in.Question,
		Artifacts: in.Artifacts, DirectoryRead: directoryRead, DirectoryWrite: directoryWrite, NoticeMessageID: notice.ID,
		Status: "active", CreatedAt: now(), MaxDelegations: maxDelegations, Notice: dispatchNotice}
	d, err := enqueue(tx, events, notice, target.ID, domain.Wakeup{TaskID: a.task.ID, AssignmentID: a.task.Assignment.ID, Reason: delegationPrefix + string(out.ID)})
	if err != nil {
		return out, err
	}
	out.DeliveryID = d.ID
	if err := bindRootBudgetDelivery(tx, activity, d); err != nil {
		return out, err
	}
	if err := tx.InsertDelegation(out); err != nil {
		return out, err
	}
	emit(events, domain.EventTask, out.Scope, out.TaskID)
	return out, nil
}

func handbackWork(tx domain.Transaction, events *[]domain.Event, a access, author, delegationID domain.ID, in domain.HandbackInput) (domain.WorkReport, error) {
	var out domain.WorkReport
	if a.task.ID == "" || (a.delegation != nil && a.delegation.ID != delegationID) ||
		(a.delegation == nil && (delegationID != "" || a.attempt.ID == "")) {
		return out, domain.Forbidden
	}
	if a.delegation != nil && a.delegation.Status == "reported" {
		return out, domain.Conflict
	}
	if strings.TrimSpace(in.Report) == "" || len(in.Report) > 8192 {
		return out, domain.Invalid
	}
	if err := collaborationArtifacts(tx, a, in.Artifacts); err != nil {
		return out, err
	}
	notice, err := collaborationMessage(tx, events, a.turn.Scope, author, "成员已提交工作报告")
	if err != nil {
		return out, err
	}
	out = domain.WorkReport{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision, DelegationID: delegationID,
		AssignmentID: a.task.Assignment.ID, MandateID: a.task.Mandate.ID, MemberID: a.member.ID, AuthorID: author, AuthorTurnID: a.turn.ID,
		AuthorAttemptID: a.attempt.ID, Report: in.Report, Artifacts: in.Artifacts, NoticeMessageID: notice.ID, CreatedAt: now(),
		AuthorityGeneration: a.task.Mandate.AuthorityGeneration}
	if a.delegation != nil {
		recipient, err := tx.Member(a.turn.Scope, a.delegation.DirectDelegator())
		if err != nil {
			return out, err
		}
		if recipient.Status != domain.MemberActive {
			return out, domain.Conflict
		}
		delivery := domain.Delivery{ID: newID(), Scope: a.turn.Scope, MessageID: notice.ID, RecipientMemberID: recipient.ID,
			State: domain.DeliveryQueued, CreatedAt: now()}
		if err := tx.InsertDelivery(delivery); err != nil {
			return out, err
		}
		out.Kind, out.DeliveryID = "delivered", delivery.ID
		emit(events, domain.EventDelivery, delivery.Scope, delivery.ID)
	} else {
		if a.policy.CoordinatorMemberID == "" || a.policy.CoordinatorMemberID == a.member.ID {
			return out, domain.Forbidden
		}
		coordinator, err := tx.Member(a.turn.Scope, a.policy.CoordinatorMemberID)
		if err != nil {
			return out, err
		}
		if coordinator.Status != domain.MemberActive || coordinator.TaskID != "" || !teamCoordinator(a.policy, coordinator.ID) {
			return out, domain.Conflict
		}
		d, err := enqueue(tx, events, notice, coordinator.ID, domain.Wakeup{Reason: "work_handback"})
		if err != nil {
			return out, err
		}
		out.Kind, out.CoordinatorMemberID, out.DeliveryID = "handback", coordinator.ID, d.ID
	}
	if err := tx.InsertWorkReport(out); err != nil {
		return out, err
	}
	emit(events, domain.EventTask, out.Scope, out.TaskID)
	return out, nil
}

func collaborationMessage(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, author domain.ID, content string) (domain.Message, error) {
	source := domain.SourceMember
	if author == domain.LocalUser {
		source = domain.SourcePolicy
	}
	return recordMessage(tx, events, scope, author, source, content)
}

func collaborationArtifacts(r domain.Reader, a access, refs []domain.ArtifactRef) error {
	for _, ref := range refs {
		v, err := r.ArtifactVersion(a.turn.Scope, ref)
		if err != nil {
			return err
		}
		allowed, err := delegationCanAccessArtifact(r, a, ref, v)
		if err != nil {
			return err
		}
		if !allowed {
			return domain.Forbidden
		}
	}
	return nil
}

func delegationCanAccessArtifact(r domain.Reader, a access, ref domain.ArtifactRef, v domain.ArtifactVersion) (bool, error) {
	if !taskArtifact(a.task, v) {
		return false, nil
	}
	if a.delegation == nil {
		return true, nil
	}
	if slices.Contains(a.delegation.Artifacts, ref) || v.AuthorID == a.member.ID {
		return true, nil
	}
	reports, err := r.ChildDelegationReports(a.turn.Scope, a.delegation.ID)
	if err != nil {
		return false, err
	}
	for _, rep := range reports {
		if slices.Contains(rep.Artifacts, ref) {
			return true, nil
		}
	}
	return false, nil
}

func delegationLineage(r domain.Reader, d domain.WorkDelegation) ([]domain.WorkDelegation, error) {
	chain := []domain.WorkDelegation{d}
	seen := map[domain.ID]bool{d.ID: true}
	cur := d
	for cur.ParentDelegationID != "" {
		if seen[cur.ParentDelegationID] || len(chain) >= 8 {
			return nil, domain.PreconditionFailed
		}
		parent, err := r.Delegation(cur.Scope, cur.ParentDelegationID)
		if err != nil {
			return nil, err
		}
		seen[parent.ID] = true
		chain = append(chain, parent)
		cur = parent
	}
	slices.Reverse(chain)
	return chain, nil
}

func delegationStateReady(state domain.RunState, requireSucceeded bool) error {
	if frozenExecutionState(state) {
		return domain.Conflict
	}
	if terminatedDelegationOwnerState(state) {
		return domain.PreconditionFailed
	}
	if requireSucceeded && state != domain.RunSucceeded {
		if scheduler.ProvenTerminal(state) {
			return domain.PreconditionFailed
		}
		return domain.Conflict
	}
	return nil
}

func delegationAuthorReady(r domain.Reader, task domain.TaskDetails, d domain.WorkDelegation, requireSucceeded bool) error {
	if d.AuthorAttemptID != "" {
		attempt, err := r.Attempt(task.ProjectID, d.AuthorAttemptID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if err == nil {
			if err := delegationStateReady(attempt.State, requireSucceeded); err != nil {
				return err
			}
		}
	}
	if d.AuthorTurnID != "" {
		turn, err := r.Turn(d.AuthorTurnID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if err == nil {
			if err := delegationStateReady(turn.State, requireSucceeded); err != nil {
				return err
			}
		}
	}
	return nil
}

func delegationLineageReady(r domain.Reader, task domain.TaskDetails, chain []domain.WorkDelegation) error {
	if err := delegationOwnerReady(r, task, chain[0]); err != nil {
		return err
	}
	for _, item := range chain {
		if err := delegationAuthorReady(r, task, item, item.DirectoryWrite != nil); err != nil {
			return err
		}
	}
	return nil
}

func delegatedWake(r domain.Reader, w domain.Wakeup, t domain.TaskDetails, p domain.Policy) (domain.WorkDelegation, error) {
	p = delegationPolicy(p, t)
	if !preparationAllowed(p) || !policyWorkerAllowed(p, w.MemberID) {
		return domain.WorkDelegation{}, domain.Forbidden
	}
	if id, ok := strings.CutPrefix(w.Reason, delegationPrefix); ok && id != "" {
		d, err := r.Delegation(w.Scope, domain.ID(id))
		if err != nil {
			return d, err
		}
		if d.TaskID != t.ID || d.TaskRevision != t.Revision || d.MandateID != t.Mandate.ID ||
			d.AuthorityGeneration != t.Mandate.AuthorityGeneration || d.AssignmentID != t.Assignment.ID ||
			d.DelegateMemberID != w.MemberID || d.DeliveryID != w.DeliveryID {
			return d, domain.PreconditionFailed
		}
		return d, nil
	}
	if id, ok := strings.CutPrefix(w.Reason, delegationReportPrefix); ok && id != "" {
		d, err := r.Delegation(w.Scope, domain.ID(id))
		if err != nil {
			return d, err
		}
		if d.TaskID != t.ID || d.TaskRevision != t.Revision || d.MandateID != t.Mandate.ID ||
			d.AuthorityGeneration != t.Mandate.AuthorityGeneration || d.AssignmentID != t.Assignment.ID ||
			d.DelegateMemberID != w.MemberID || d.Status != "active" {
			return d, domain.PreconditionFailed
		}
		ok, err := r.HasChildDelegationReportDelivery(w.Scope, d.ID, w.DeliveryID)
		if err != nil {
			return d, err
		}
		if !ok {
			authorID, batch := strings.CutPrefix(string(w.ID), domain.DelegationBatchIDPrefix)
			if !batch {
				return d, domain.PreconditionFailed
			}
			author, err := r.Turn(domain.ID(authorID))
			if err != nil {
				return d, err
			}
			parent, err := r.Wakeup(author.WakeupID)
			if err != nil {
				return d, err
			}
			if author.Scope != w.Scope || author.MemberID != w.MemberID ||
				parent.TaskID != w.TaskID || parent.AssignmentID != w.AssignmentID ||
				(parent.Reason != delegationPrefix+string(d.ID) && parent.Reason != delegationReportPrefix+string(d.ID)) {
				return d, domain.PreconditionFailed
			}
		}
		return d, nil
	}
	return domain.WorkDelegation{}, domain.Forbidden
}

func frozenExecutionState(state domain.RunState) bool {
	return state == domain.RunUnknown || state == domain.RunCancelRequested
}

func terminatedDelegationOwnerState(state domain.RunState) bool {
	return state == domain.RunAborted || state == domain.RunAbortedAfterCrash || state == domain.RunFailedReconciled
}

func delegationOwnerReady(r domain.Reader, task domain.TaskDetails, d domain.WorkDelegation) error {
	if task.ActiveAttemptID != "" {
		active, err := r.Attempt(task.ProjectID, task.ActiveAttemptID)
		if err != nil {
			return err
		}
		if frozenExecutionState(active.State) {
			return domain.Conflict
		}
		if active.TurnID != "" {
			turn, err := r.Turn(active.TurnID)
			if err != nil {
				return err
			}
			if frozenExecutionState(turn.State) {
				return domain.Conflict
			}
		}
		if d.AuthorAttemptID == task.ActiveAttemptID && terminatedDelegationOwnerState(active.State) {
			return domain.PreconditionFailed
		}
	}
	if d.AuthorAttemptID != "" && d.AuthorAttemptID != task.ActiveAttemptID {
		authorAttempt, err := r.Attempt(task.ProjectID, d.AuthorAttemptID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if err == nil {
			if frozenExecutionState(authorAttempt.State) {
				return domain.Conflict
			}
			if terminatedDelegationOwnerState(authorAttempt.State) {
				return domain.PreconditionFailed
			}
		}
	}
	if d.AuthorTurnID != "" {
		authorTurn, err := r.Turn(d.AuthorTurnID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return err
		}
		if err == nil {
			if frozenExecutionState(authorTurn.State) {
				return domain.Conflict
			}
			if terminatedDelegationOwnerState(authorTurn.State) {
				return domain.PreconditionFailed
			}
		}
	}
	return nil
}

func (s *Service) delegationForLaunch(r domain.Reader, w domain.Wakeup, task domain.TaskDetails, p domain.Policy, member domain.Member) (domain.WorkDelegation, error) {
	d, err := delegatedWake(r, w, task, p)
	if err != nil {
		return d, err
	}
	if d.Status != "active" {
		return d, domain.PreconditionFailed
	}
	if d.Directory() != nil {
		if _, _, err := activeDelegationDirectory(r, task, d); err != nil {
			return d, err
		}
	} else {
		chain, err := delegationLineage(r, d)
		if err != nil {
			return d, err
		}
		for _, item := range chain {
			if item.Status != "active" {
				return d, domain.PreconditionFailed
			}
		}
		if err := delegationLineageReady(r, task, chain); err != nil {
			return d, err
		}
	}
	return d, s.delegationEligibility(r, member, task.ID, d.Artifacts, d.DirectoryRead != nil, d.DirectoryWrite != nil)
}

func taskArtifact(task domain.TaskDetails, v domain.ArtifactVersion) bool {
	return task.ID != "" && v.SourceTaskID == task.ID
}
