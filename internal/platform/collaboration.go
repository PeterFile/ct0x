package platform

import (
	"context"
	"errors"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

const delegationPrefix = "delegation:"

func usesTaskLocalContext(reason string) bool {
	return strings.HasPrefix(reason, delegationPrefix) || strings.HasPrefix(reason, verifierPrefix)
}

func (s *Service) Delegations(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.Page[domain.WorkDelegation], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.WorkDelegation], error) {
		if _, err := r.Task(scope, id); err != nil {
			return domain.Page[domain.WorkDelegation]{}, err
		}
		return r.Delegations(scope, id, q)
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
	if a.turn.ChannelID != scope.ChannelID || (scope.ThreadID != "" && scope.ThreadID != a.turn.ThreadID) || a.turn.MemberID != t.Assignment.MemberID {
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

func (s *Service) delegationEligibility(r domain.Reader, member domain.Member, taskID domain.ID, artifacts []domain.ArtifactRef, directoryRead bool) error {
	if member.Status != domain.MemberActive || (member.TaskID != "" && member.TaskID != taskID) ||
		!memberAllowsTool(member, domain.ToolHandbackWork) {
		return domain.Forbidden
	}
	if len(artifacts) > 0 && !memberAllowsTool(member, domain.ToolReadArtifact) {
		return domain.Problem{Code: domain.Forbidden, Message: "带成果版本的委派需要协作成员有读取成果权限"}
	}
	if directoryRead && (!memberAllowsTool(member, domain.ToolReadArtifact) || !memberAllowsTool(member, domain.ToolListWorkspaceDirectory)) {
		return domain.Problem{Code: domain.Forbidden, Message: "目录委派需要协作成员有读取文件和列目录权限"}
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
	if a.attempt.ID == "" || a.task.Status != domain.TaskOpen || in.DelegateMemberID == a.member.ID {
		return out, domain.Forbidden
	}
	if terminatedDelegationOwnerState(a.attempt.State) || terminatedDelegationOwnerState(a.turn.State) {
		return out, domain.Problem{Code: domain.PreconditionFailed, Message: "负责人当前执行已结束，需开始新的执行才能发起委派。"}
	}
	if strings.TrimSpace(in.Question) == "" || len(in.Question) > 4096 {
		return out, domain.Invalid
	}
	if !preparationAllowed(a.policy) {
		return out, domain.Forbidden
	}
	target, err := tx.Member(a.turn.Scope, in.DelegateMemberID)
	if err != nil {
		return out, err
	}
	if err := s.delegationEligibility(tx, target, a.task.ID, in.Artifacts, in.DirectoryRead != nil); err != nil {
		return out, err
	}
	if err := collaborationArtifacts(tx, a, in.Artifacts); err != nil {
		return out, err
	}
	var directoryRead *domain.DelegationDirectoryRead
	if in.DirectoryRead != nil {
		root, _, _, err := bindDelegationDirectory(tx, a, *in.DirectoryRead)
		if err != nil {
			return out, err
		}
		directoryRead = &root
	}
	notice, err := collaborationMessage(tx, events, a.turn.Scope, author, in.Question)
	if err != nil {
		return out, err
	}
	out = domain.WorkDelegation{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision,
		AssignmentID: a.task.Assignment.ID, MandateID: a.task.Mandate.ID, AuthorityGeneration: a.task.Mandate.AuthorityGeneration,
		OwnerMemberID: a.member.ID, AuthorID: author, AuthorTurnID: a.turn.ID, AuthorAttemptID: a.attempt.ID, DelegateMemberID: target.ID, Question: in.Question,
		Artifacts: in.Artifacts, DirectoryRead: directoryRead, NoticeMessageID: notice.ID, Status: "active", CreatedAt: now(), MaxDelegations: min(4, a.policy.DiscussionBudget)}
	d, err := enqueue(tx, events, notice, target.ID, domain.Wakeup{TaskID: a.task.ID, AssignmentID: a.task.Assignment.ID, Reason: delegationPrefix + string(out.ID)})
	if err != nil {
		return out, err
	}
	out.DeliveryID = d.ID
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
	notice, err := collaborationMessage(tx, events, a.turn.Scope, author, in.Report)
	if err != nil {
		return out, err
	}
	out = domain.WorkReport{ID: newID(), Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision, DelegationID: delegationID,
		AssignmentID: a.task.Assignment.ID, MandateID: a.task.Mandate.ID, MemberID: a.member.ID, AuthorID: author, AuthorTurnID: a.turn.ID,
		AuthorAttemptID: a.attempt.ID, Report: in.Report, Artifacts: in.Artifacts, NoticeMessageID: notice.ID, CreatedAt: now(),
		AuthorityGeneration: a.task.Mandate.AuthorityGeneration}
	if a.delegation != nil {
		owner, err := tx.Member(a.turn.Scope, a.delegation.OwnerMemberID)
		if err != nil {
			return out, err
		}
		if owner.Status != domain.MemberActive {
			return out, domain.Conflict
		}
		d, err := enqueue(tx, events, notice, owner.ID, domain.Wakeup{TaskID: a.task.ID, AssignmentID: a.task.Assignment.ID, Reason: "delegation_report"})
		if err != nil {
			return out, err
		}
		out.Kind, out.DeliveryID = "delivered", d.ID
	} else {
		if a.policy.CoordinatorMemberID == "" || a.policy.CoordinatorMemberID == a.member.ID {
			return out, domain.Forbidden
		}
		coordinator, err := tx.Member(a.turn.Scope, a.policy.CoordinatorMemberID)
		if err != nil {
			return out, err
		}
		if coordinator.Status != domain.MemberActive || coordinator.TaskID != "" {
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
		if !taskArtifact(a.task, v) || (a.delegation != nil && !slices.Contains(a.delegation.Artifacts, ref) &&
			(v.AuthorID != a.member.ID || v.SourceTaskID != a.task.ID)) {
			return domain.Forbidden
		}
	}
	return nil
}

func delegatedWake(r domain.Reader, w domain.Wakeup, t domain.TaskDetails, p domain.Policy) (domain.WorkDelegation, error) {
	id, ok := strings.CutPrefix(w.Reason, delegationPrefix)
	if !ok || id == "" || !preparationAllowed(p) {
		return domain.WorkDelegation{}, domain.Forbidden
	}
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
	if d.DirectoryRead != nil {
		if _, _, err := activeDelegationDirectory(r, task, d); err != nil {
			return d, err
		}
	} else if err := delegationOwnerReady(r, task, d); err != nil {
		return d, err
	}
	return d, s.delegationEligibility(r, member, task.ID, d.Artifacts, d.DirectoryRead != nil)
}

func taskArtifact(task domain.TaskDetails, v domain.ArtifactVersion) bool {
	return task.ID != "" && v.SourceTaskID == task.ID
}
