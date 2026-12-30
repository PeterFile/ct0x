package platform

import (
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

type teamRequest struct {
	TaskID         domain.ID              `json:"task_id,omitempty"`
	RootMessageID  domain.ID              `json:"root_message_id,omitempty"`
	Role           string                 `json:"role"`
	ProfileID      domain.ID              `json:"profile_id,omitempty"`
	InviteMemberID domain.ID              `json:"invite_member_id,omitempty"`
	Lifecycle      domain.MemberLifecycle `json:"lifecycle"`
}

func teamCoordinator(p domain.Policy, member domain.ID) bool {
	return p.CoordinatorMemberID == member && (len(p.AllowedWorkerIDs) == 0 || slices.Contains(p.AllowedWorkerIDs, member))
}

func delegationPolicy(p domain.Policy, task domain.TaskDetails) domain.Policy {
	if p.ID == "" && task.Mandate != nil && task.Mandate.AuthorityKind == domain.ExplicitAuthority {
		p.Enabled, p.AllowPreparation, p.DiscussionBudget, p.MaxInviteHops = true, true, 4, 1
	}
	return p
}

func teamRequestRoot(r domain.Reader, a access, source domain.ID) (domain.ID, error) {
	wakes, err := r.TurnWakeups(a.turn.ID)
	if err != nil {
		return "", err
	}
	var root domain.ID
	for _, wake := range wakes {
		if source != "" {
			delivery, err := r.Delivery(a.turn.Scope, wake.DeliveryID)
			if err != nil {
				return "", err
			}
			if delivery.MessageID != source {
				continue
			}
		}
		activity, err := r.RootBudgetActivity(a.turn.Scope, wake.DeliveryID)
		if err != nil {
			return "", err
		}
		if root != "" && root != activity.RootMessageID {
			return "", domain.Problem{Code: domain.Invalid, Message: "请选择本轮需要组队的原消息"}
		}
		root = activity.RootMessageID
	}
	if root == "" {
		return "", domain.Forbidden
	}
	return root, nil
}

func (s *Service) teamMemberReady(node *executionNode, m domain.Member, taskID domain.ID) bool {
	status := s.assignedStatus(node, m.ProviderID, m.AssignedAccount)
	if !readyProvider(status) || status.Connectivity == domain.ConnectivityUnavailable {
		return false
	}
	return taskID == "" || s.supportsMCPTools(status) && memberAllowsTool(m, domain.ToolHandbackWork)
}

func (s *Service) toolCreateMember(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolCreateMemberInput) (domain.Member, error) {
	var out domain.Member
	scope := a.turn.Scope
	p := a.policy
	if a.task.ID != "" && in.TaskID != a.task.ID || a.delegation != nil {
		return out, domain.Forbidden
	}
	in.Name, in.Role = strings.TrimSpace(in.Name), strings.TrimSpace(in.Role)
	if in.InviteMemberID != "" && in.ProfileID != "" {
		return out, domain.Problem{Code: domain.Invalid, Message: "参数 invite_member_id 与 profile_id 不能同时提供，请只保留其中一个"}
	}
	if in.Name == "" && in.Role == "" && in.ProfileID == "" && in.InviteMemberID == "" {
		return out, domain.Problem{Code: domain.Invalid, Message: "至少需要提供 name、role、profile_id 或 invite_member_id 中的一项"}
	}
	req := teamRequest{TaskID: in.TaskID, InviteMemberID: in.InviteMemberID, ProfileID: in.ProfileID, Lifecycle: domain.Temporary, Role: strings.Join(strings.Fields(in.Role), " ")}
	if req.Role == "" && in.InviteMemberID == "" && in.ProfileID == "" {
		req.Role = in.Name
	}
	var owner domain.ID
	if in.TaskID != "" {
		task, err := tx.Task(scope, in.TaskID)
		if err != nil {
			return out, err
		}
		if task.Status != domain.TaskOpen || task.Assignment == nil || task.Assignment.Status != domain.AssignmentActive ||
			task.Mandate == nil || task.Mandate.ID != task.Assignment.MandateID {
			return out, domain.PreconditionFailed
		}
		if _, err := taskAuthority(tx, scope, task); err != nil {
			return out, err
		}
		p = delegationPolicy(p, task)
		owner = task.Assignment.MemberID
	} else {
		root, err := teamRequestRoot(tx, a, in.SourceMessageID)
		req.RootMessageID = root
		if err != nil {
			return out, err
		}
	}
	defaultChatRecruitment := p.ID == "" && in.TaskID == "" && a.wakeup.Reason == "message" && teamCoordinator(p, a.member.ID)
	if !defaultChatRecruitment && !preparationAllowed(p) {
		return out, domain.Problem{Code: domain.Forbidden, Message: "当前协作设置不允许增员"}
	}
	project, err := tx.Project(scope.ProjectID)
	if err != nil {
		return out, err
	}
	node, err := s.executionNode(project.NodeID)
	if err != nil {
		return out, err
	}
	setup := chatRouteSetup{project: project, policy: p, node: node}
	viable := func(m domain.Member) bool {
		if m.Status != domain.MemberActive || m.ID == owner || m.ID == a.member.ID || m.TaskID != "" && m.TaskID != in.TaskID || !policyWorkerAllowed(p, m.ID) {
			return false
		}
		return s.teamMemberReady(node, m, in.TaskID)
	}
	digest := hash(string(auditPayload(req)))
	record := domain.IdempotencyRecord{Operation: "team_member", ActorID: domain.Platform, ScopeID: scope.ChannelID, Key: digest, PayloadSHA256: digest, CreatedAt: now()}
	prior, err := tx.ReserveIdempotency(record)
	if err != nil {
		return out, err
	}
	if prior != nil {
		m, err := tx.Member(scope, prior.RecordID)
		if err != nil {
			return out, err
		}
		if !viable(m) {
			return out, domain.Problem{Code: domain.Conflict, Message: "本次组队的成员已退出或不可用，请另选成员"}
		}
		return m, nil
	}
	count := 0
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := tx.Members(scope, q)
		if err != nil {
			return out, err
		}
		count += len(page.Items)
		for _, member := range page.Items {
			if in.InviteMemberID != "" {
				if member.ID == in.InviteMemberID && viable(member) {
					out = member
				}
				continue
			}
			if member.Lifecycle == domain.Temporary && member.CreatorID != domain.LocalUser {
				continue
			}
			peer := publicMember(member)
			if in.ProfileID != "" && member.ProfileID != in.ProfileID || in.Role != "" && peer.Role != in.Role ||
				in.Role == "" && in.ProfileID == "" && peer.Name != in.Name {
				continue
			}
			if (out.ID == "" || peer.Name == in.Name) && viable(member) {
				out = member
			}
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	if out.ID == "" {
		if in.InviteMemberID != "" || len(p.AllowedWorkerIDs) != 0 {
			return out, domain.Forbidden
		}
		retiring, err := tx.RetiringMemberCount(scope)
		if err != nil {
			return out, err
		}
		if count+retiring >= p.MaxMembers {
			return out, domain.Problem{Code: domain.Conflict, Message: "频道成员已满，请先完成现有分工"}
		}
		input, err := s.teamMemberInput(tx, setup, a.member, in)
		if err != nil {
			return out, err
		}
		out, err = saveMember(tx, scope, "", a.member.ID, input, "", domain.CreatedJoin)
		if err != nil {
			return out, err
		}
		if !viable(out) {
			return domain.Member{}, domain.Problem{Code: domain.Unavailable, Message: "没有可用且具备所需工具的 Agent"}
		}
		emit(events, domain.EventMember, scope, out.ID)
		content := a.member.Name + "创建了临时成员「" + out.Name + "」（角色：" + out.Role + "）"
		if out.TaskID == "" {
			content += "，已加入频道"
		}
		if _, err := recordTaskMessage(tx, events, scope, out.TaskID, out.ID, domain.SourcePlatform, content); err != nil {
			return domain.Member{}, err
		}
	}
	record.RecordID, record.Result = out.ID, auditPayload(out.ID)
	if err := tx.CompleteIdempotency(record); err != nil {
		return domain.Member{}, err
	}
	return out, tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: scope, ActorID: a.member.ID, Type: "team_member", EntityType: "member", EntityID: out.ID, Payload: auditPayload(req), CreatedAt: now()})
}

func (s *Service) teamMemberInput(r domain.Reader, setup chatRouteSetup, actor domain.Member, in domain.ToolCreateMemberInput) (domain.MemberInput, error) {
	input := domain.MemberInput{Name: in.Name, Role: in.Role, Lifecycle: domain.Temporary, TaskID: in.TaskID}
	eligible := func(profile domain.AgentProfile) bool {
		if !s.eligibleChatProfile(setup, profile) {
			return false
		}
		tools, _ := profileTools(profile)
		m := domain.Member{AssignedAccount: profile.AssignedAccount, MemberInput: domain.MemberInput{ProviderID: profile.ProviderID, Tools: tools}}
		return s.teamMemberReady(setup.node, m, in.TaskID)
	}
	if in.ProfileID != "" {
		profile, err := r.Profile(in.ProfileID)
		if err != nil {
			return input, err
		}
		if !eligible(profile) {
			return input, domain.Forbidden
		}
		input.ProfileID = profile.ID
		return input, nil
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Profiles(q)
		if err != nil {
			return input, err
		}
		for _, profile := range page.Items {
			if (in.Role != "" && profile.Role == in.Role || in.Role == "" && profile.Name == in.Name) && eligible(profile) {
				input.ProfileID = profile.ID
				return input, nil
			}
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	input.ProviderID, input.Model = setup.policy.DefaultProviderID, setup.policy.DefaultModel
	if input.ProviderID == "" {
		input.ProviderID, input.Model = actor.ProviderID, actor.Model
	}
	if input.Name == "" {
		input.Name = in.Role
	}
	return input, nil
}

func releaseTaskTeam(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, task domain.ID) error {
	members, err := tx.SettledTeamMembers(scope, task)
	if err != nil {
		return err
	}
	for _, member := range members {
		if err := suppressTeamDelegations(tx, events, scope, member.ID); err != nil {
			return err
		}
		member.Status = domain.MemberLeft
		if err := tx.SaveMember(member); err != nil {
			return err
		}
		emit(events, domain.EventMember, scope, member.ID)
	}
	return nil
}

func suppressTeamDelegations(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID) error {
	pending, err := tx.PendingMemberDelegations(scope, id)
	if err != nil {
		return err
	}
	for _, wake := range pending {
		if err := suppressWake(tx, events, wake); err != nil {
			return err
		}
		if err := settleSuppressedDelegation(tx, events, wake); err != nil {
			return err
		}
	}
	return nil
}
