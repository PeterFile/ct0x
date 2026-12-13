package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

const systemPrompt = "你是 Agent Workspace 的协作成员。仅使用本轮授权的范围、资料和工具。以最新有效事实与任务约束为准。未经用户授权，不得开工或扩大权限。用户接纳前，交付和验证均不表示任务已完成。"
const maxPromptBytes = 64 << 10

type preparedRun struct {
	request        domain.RunRequest
	nativeBaseline domain.NativeInventoryReference
	pinnedVerifier *preparedPinnedVerification
	sequence       int64
	revision       string
	session        domain.Session
	delivered      deliveredContext
}

func (s *Service) prepareRun(ctx context.Context, job run) (plan preparedRun, err error) {
	req := &plan.request
	*req = domain.RunRequest{ProviderID: job.member.ProviderID, Model: job.member.Model, ThinkingLevel: job.member.ThinkingLevel,
		SessionID: job.session.ID, PromptCacheKey: string(job.session.ID), SystemPrompt: systemPrompt, ClaimToken: job.turn.ClaimToken, Trust: domain.TrustedLocal}
	if s.cfg.MCPURL != "" {
		req.MCPURL, req.MCPToken = s.cfg.MCPURL, job.turn.ClaimToken
	}
	if usesTaskLocalContext(job.wakeup.Reason) {
		req.SessionID = job.turn.ID
		req.SingleUse = true
		req.PromptCacheKey = string(job.wakeup.ID)
		verifying := strings.HasPrefix(job.wakeup.Reason, verifierPrefix)
		if verifying {
			req.MCPURL = s.verifierMCPURL()
			if req.MCPURL == "" {
				return plan, domain.Unavailable
			}
		}
		err = s.prepareCollaborationRun(ctx, job.wakeup, req, verifying)
		return plan, err
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		scope := job.turn.Scope
		if err := runtimeMemberCurrent(tx, job); err != nil {
			return err
		}
		input := contextpack.Input{Scope: scope, Responsibility: job.member.Role, MaxBytes: maxPromptBytes}
		if strings.TrimSpace(input.Responsibility) == "" {
			input.Responsibility = "频道协作成员"
		}
		p, err := policy(tx, scope)
		if err != nil {
			return err
		}
		req.NetworkMode, err = policyNetworkMode(tx, p)
		if err != nil {
			return err
		}
		if isDiscussionWake(job.wakeup.Reason) {
			if err := checkDiscussionWake(tx, job.wakeup); err != nil {
				return err
			}
			req.SystemPrompt += " 当前回合是定向讨论，请在原频道直接回答原问题。没有新问题时不要再次唤醒队友。"
		}
		var assignment domain.ID
		var artifactRefs, sharedDependencies []domain.ArtifactRef
		var task domain.TaskDetails
		if job.turn.TaskID == "" {
			req.SystemPrompt += " 用户希望指定队友本人回答时，结合原话和上下文，通过 list_members 确认唯一成员 ID，用 send_message 的 recipient_member_ids 定向邀请一次并引用原问题。检查 deliveries 是否有目标投递。已投递时让对方直接回答，不代答、不建任务。未投递时说明原因，不声称对方已收到。"
			input.Facts, err = tx.ContextFacts(scope, "")
			if err != nil {
				return err
			}
			if teamCoordinator(p, job.member.ID) && memberAllowsTool(job.member, domain.ToolCreateMember) {
				if p.ID == "" {
					req.SystemPrompt += " 可为用户明确授权的任务用 create_member 传入 task_id 组队。执行分工由负责人决定。"
				} else if preparationAllowed(p) {
					req.SystemPrompt += " 你可按需用 create_member 为频道或已准入的 task_id 组队。执行分工由任务负责人决定。"
				}
			}
			if memberAllowsTool(job.member, domain.ToolReadHistory) {
				req.SystemPrompt += " 历史中 excerpt_only 是短摘，用 read_history 按 message_id 核对原文。"
			}
			if err := loadChatBoard(tx, job, p, &input); err != nil {
				return err
			}
		} else {
			task, err = tx.Task(scope, job.turn.TaskID)
			if err != nil {
				return err
			}
			if task.Mandate == nil || task.Assignment == nil || task.Assignment.ID != job.wakeup.AssignmentID ||
				(job.attempt.ID != "" && job.attempt.TaskRevision != task.Revision) {
				return domain.PreconditionFailed
			}
			if _, err := taskAuthority(tx, scope, task); err != nil {
				return err
			}
			for _, dep := range task.Pins {
				if dep.Pin == nil {
					continue
				}
				if dep.Pin.VersionID == "" {
					sub, err := tx.Submission(scope, dep.Pin.SubmissionID)
					if errors.Is(err, domain.NotFound) {
						continue
					}
					if err != nil {
						return err
					}
					input.TextDependencies = append(input.TextDependencies, contextpack.TextDependency{TaskID: sub.TaskID,
						SubmissionID: sub.ID, TaskRevision: sub.TaskRevision, Summary: sub.Summary})
					continue
				}
				artifactRefs = append(artifactRefs, dep.Pin.ArtifactRef)
				if dep.SourceChannel.Crosses(scope) {
					sharedDependencies = append(sharedDependencies, dep.Pin.ArtifactRef)
				}
			}
			input.TaskID, input.TaskRevision, assignment = task.ID, task.Revision, task.Assignment.ID
			facts, err := taskPromptFacts(tx, scope, task)
			if err != nil {
				return err
			}
			input.Facts = facts
			req.SystemPrompt += " 在授权范围内自主规划、检查和测试。仅在用户明确要求时等待方案确认。当本轮提供 work_inputs 时，逐项调用 confirm_work_input 确认后再按修订执行。"
			if preparationAllowed(delegationPolicy(p, task)) && memberAllowsTool(job.member, domain.ToolDelegateWork) {
				req.SystemPrompt += " 需要分工时按本次所需最小范围用 delegate_work 委派。可结束本轮，平台在本批全部交回或有失败时通知你汇总。"
				if p.CoordinatorMemberID != "" && p.CoordinatorMemberID != job.member.ID && teamCoordinator(p, p.CoordinatorMemberID) && memberAllowsTool(job.member, domain.ToolSendMessage) {
					req.SystemPrompt += " 如需增员，可用 send_message 向管理员 " + string(p.CoordinatorMemberID) + " 说明任务 ID 和所需职责。"
				}
				if memberAllowsTool(job.member, domain.ToolListMembers) {
					req.SystemPrompt += " 可用 list_members 查看可用队友。"
					team, err := tx.Members(scope, domain.PageQuery{Limit: 200})
					if err != nil {
						return err
					}
					for _, member := range team.Items {
						if member.TaskID == task.ID && member.ID != job.member.ID && policyWorkerAllowed(p, member.ID) && len(input.TaskTeam) < 12 {
							input.TaskTeam = append(input.TaskTeam, contextpack.Teammate{ID: member.ID, Name: textExcerpt(member.Name, 100), Role: textExcerpt(member.Role, 200)})
						}
					}
				}
			}
			reports, err := tx.WorkReports(scope, task.ID, domain.PageQuery{Limit: 8})
			if err != nil {
				return err
			}
			for _, report := range reports.Items {
				if report.TaskRevision == task.Revision {
					input.Reports = append(input.Reports, contextpack.Report{ID: report.ID, MemberID: report.MemberID, AssignmentID: report.AssignmentID, DelegationID: report.DelegationID,
						Text: textExcerpt(report.Report, 500), Artifacts: report.Artifacts[:min(4, len(report.Artifacts))]})
				}
			}
		}
		input.Permissions, input.Worktree, err = workspacePermissions(tx, access{turn: job.turn, member: job.member, task: task, attempt: job.attempt}, job.grants)
		if err != nil {
			return err
		}
		if input.Worktree != nil {
			req.CWD = input.Worktree.Path
		} else if len(job.grants) > 0 {
			req.SystemPrompt += " 仅在本次任务授权范围内使用原生工具或文件工具。只读调查不得修改文件，无法访问时说明限制。"
		} else if job.wakeup.TaskID == "" {
			req.SystemPrompt += " 普通聊天不能直接读写项目。用户要求分析项目或修改并测试时，通过 create_task 指向用户原话，分别选择 read_only_investigation 或 workspace_write。用户要求先讨论或明确要求等待方案确认时，只在频道回复，不派工。受邀 Review 时在频道回复检查意见。"
		}
		experiences, err := memberExperiences(tx, access{turn: job.turn, member: job.member, task: task}, "", domain.PageQuery{Limit: 12})
		if err != nil {
			return err
		}
		for _, experience := range experiences.Items {
			if input.TaskID == "" && experience.RetiredAt == nil || input.TaskID != "" && experience.TaskID == input.TaskID {
				input.Experience = append(input.Experience, experience)
			}
		}
		shared, err := sharedExperience(tx, job.wakeup)
		if err != nil {
			return err
		}
		if shared.ID != "" && (input.TaskID == "" || shared.TaskID == input.TaskID) {
			input.SharedExperienceID = shared.ID
			input.Experience = append([]domain.ProjectExperience{shared}, input.Experience...)
		}
		for _, e := range input.Experience {
			if e.Artifact != nil {
				artifactRefs = append(artifactRefs, *e.Artifact)
			}
			if e.Retirement != nil && e.Retirement.Artifact != nil {
				artifactRefs = append(artifactRefs, *e.Retirement.Artifact)
			}
		}
		input.ArtifactReads, err = tx.ArtifactReadReferences(scope, job.member.ID, artifactRefs)
		if err != nil {
			return err
		}
		grantRevision, err := artifactGrantRevisionPrefix(tx, scope, job.member.ID)
		if err != nil {
			return err
		}
		if len(input.TextDependencies) != 0 {
			text, err := json.Marshal(input.TextDependencies)
			if err != nil {
				return err
			}
			grantRevision += "text-dependencies:" + hash(string(text)) + ":"
		}
		for _, ref := range sharedDependencies {
			if !slices.ContainsFunc(input.ArtifactReads, func(read domain.ArtifactReadReference) bool { return read.ArtifactRef == ref }) {
				return domain.Forbidden
			}
		}
		var skillIDs []domain.ID
		if len(job.member.Skills) != 0 {
			type skillSourceKey struct {
				source domain.SkillSource
				uri    string
			}
			selected := make(map[skillSourceKey]domain.SkillSnapshot)
			for q := (domain.PageQuery{Limit: 100}); ; {
				page, err := tx.Skills(scope, "", q)
				if err != nil {
					return err
				}
				for _, skill := range page.Items {
					explicit := slices.Contains(job.member.Skills, string(skill.ID))
					if !explicit && (skill.SourceMissing || skill.Conflict || !slices.Contains(job.member.Skills, skill.Name)) {
						continue
					}
					key := skillSourceKey{source: skill.Source, uri: skill.SourceURI}
					prev := selected[key]
					prevExplicit := prev.ID != "" && slices.Contains(job.member.Skills, string(prev.ID))
					if prev.ID == "" || (explicit && !prevExplicit) || (explicit == prevExplicit && skillObservedAt(prev).Before(skillObservedAt(skill))) {
						selected[key] = skill
					}
				}
				if page.NextCursor == "" {
					break
				}
				q.Before = page.NextCursor
			}
			for _, skill := range selected {
				skillIDs = append(skillIDs, skill.ID)
			}
			slices.Sort(skillIDs)
			for _, id := range skillIDs {
				if err := tx.BindSkill(job.turn.ID, id, now()); err != nil {
					return err
				}
				input.Permissions = append(input.Permissions, "skill_snapshot:"+string(id))
			}
		}
		if err := loadSessionSummary(tx, job.session, assignment, &input); err != nil {
			return err
		}
		status := s.nodeProviderStatus(job.node, job.member.ProviderID)
		if s.supportsMCPTools(status) && memberAllowsTool(job.member, domain.ToolProposeTaskDecision) {
			req.SystemPrompt += " 能自行判断就继续。确有取舍时用 propose_task_decision 的 items 一次问清，列出选项、影响和推荐理由。提问成功后结束本轮，收到回答再继续。普通回答不能代替授权。"
		}
		serialized, err := json.Marshal(struct {
			Policy        domain.ID
			Coordinator   domain.ID `json:"coordinator,omitempty"`
			Task          domain.ID
			Assignment    domain.ID
			TaskRevision  int64
			Role          string
			Tools         []domain.ToolName
			Permissions   []string
			Facts         []domain.ContextFact
			Experience    []domain.ProjectExperience
			Skills        []domain.ID
			Node          domain.ExecutionNodeID
			Provider      domain.ProviderSelection
			Account       string
			Model         string
			ThinkingLevel string
			ArtifactReads []domain.ArtifactReadReference `json:"ArtifactReads,omitempty"`
			Summary       *contextpack.Summary           `json:"Summary,omitempty"`
			Worktree      *contextpack.WorktreeTarget    `json:"Worktree,omitempty"`
		}{p.ID, p.CoordinatorMemberID, input.TaskID, assignment, input.TaskRevision, input.Responsibility, job.member.Tools, input.Permissions, input.Facts, input.Experience, skillIDs, job.node.ID, status.Selection(), status.PiAccountProvider, req.Model, req.ThinkingLevel, input.ArtifactReads, input.Summary, input.Worktree})
		if err != nil {
			return err
		}
		pending, err := runBatchMessages(tx, job.turn)
		if err != nil {
			return err
		}
		input.Pending = pending
		resume := job.session.NativeSessionID != "" && status.Capabilities.Resume
		build := func(revision string) ([]byte, error) {
			plan.revision = revision
			req.NativeSessionID, input.AfterSequence = "", 0
			if resume {
				switch job.session.ContextRevision {
				case revision:
					req.NativeSessionID = job.session.NativeSessionID
					input.AfterSequence = job.session.DeliveredThroughSequence
				case "compacted:" + revision:
					req.NativeSessionID = job.session.NativeSessionID
				}
			}
			deliveredThrough, err := loadRunHistory(tx, job, assignment, &input)
			if err != nil {
				return nil, err
			}
			packed, err := contextpack.Build(input)
			if err != nil {
				return nil, err
			}
			plan.sequence, err = confirmedContextThrough(packed, input.AfterSequence, deliveredThrough)
			return packed, err
		}
		packed, err := build(grantRevision + hash(string(serialized)))
		var budget *contextpack.BudgetError
		if input.Summary != nil && input.AfterSequence == 0 && errors.As(err, &budget) {
			input.Summary, input.SummaryEvidence, input.SummarySnapshot, input.SummaryManifest = nil, nil, nil, nil
			packed, err = build(grantRevision + hash("without compaction summary\n"+string(serialized)))
		}
		if err != nil {
			return err
		}
		if req.NativeSessionID == "" && (job.session.NativeSessionID != "" ||
			job.session.ContextRevision != "" && job.session.ContextRevision != plan.revision) {
			session, err := rotateRunSession(tx, events, job, input.Summary)
			if err != nil {
				return err
			}
			job.turn.SessionID, job.session = session.ID, session
			req.SessionID, req.PromptCacheKey = session.ID, string(session.ID)
		}
		plan.session = job.session
		plan.delivered, err = describeDeliveredContext(packed, job, input.TaskID, input.TaskRevision, assignment)
		if err != nil {
			return err
		}
		req.ContextGeneration = contextGeneration(job.session, plan.revision)
		req.Prompt = string(packed)
		return nil
	})
	return plan, err
}

func runtimeMemberCurrent(r domain.Reader, job run) error {
	member, err := r.Member(job.turn.Scope, job.member.ID)
	if err != nil {
		return err
	}
	if member.Status != domain.MemberActive || member.ProviderID != job.member.ProviderID ||
		member.Model != job.member.Model || member.ThinkingLevel != job.member.ThinkingLevel ||
		member.TaskID != "" && member.TaskID != job.turn.TaskID || !slices.Equal(member.Tools, job.member.Tools) ||
		!slices.Equal(member.Skills, job.member.Skills) {
		return domain.PreconditionFailed
	}
	return nil
}

func taskPromptFacts(r domain.Reader, scope domain.Scope, task domain.TaskDetails) ([]domain.ContextFact, error) {
	facts, err := r.ContextFacts(scope, task.ID)
	if err != nil {
		return facts, err
	}
	goal := slices.IndexFunc(facts, func(f domain.ContextFact) bool { return f.Kind == domain.FactGoal })
	origin := task.Mandate.OriginMessageID
	if goal < 0 && origin == "" {
		return facts, nil
	}
	text, err := loadTaskPromptText(r, scope, task)
	if err != nil {
		return nil, err
	}
	if goal >= 0 {
		if text.Title == "" {
			return slices.Delete(facts, goal, goal+1), nil
		}
		facts[goal].Content = text.Title
		if text.parentTaskID != "" {
			facts[goal].Content, err = preparationGoal(r, scope, text)
			if err != nil {
				return nil, err
			}
		} else if text.includeDescription && text.Description != "" {
			facts[goal].Content = text.Title + "\n" + text.Description
		}
		if text.AcceptanceSourceID != "" {
			facts = append(facts, domain.ContextFact{Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, Revision: facts[goal].Revision,
				Kind: domain.FactConstraint, Content: "补充要求：" + text.Acceptance, SourceMessageID: text.AcceptanceSourceID,
				SourceSequence: text.acceptanceSequence, ConfirmedAt: facts[goal].ConfirmedAt})
		}
		return facts, nil
	}
	if text.Title == "" {
		return facts, nil
	}
	message, err := r.Message(scope, origin)
	if err != nil {
		return nil, err
	}
	content := text.Title
	if text.Description != "" {
		content += "\n" + text.Description
	}
	if text.Acceptance != "" {
		content += "\n补充要求：" + text.Acceptance
	}
	return append(facts, domain.ContextFact{Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, Revision: 1,
		Kind: domain.FactGoal, Content: content, SourceMessageID: origin,
		SourceSequence: message.Sequence, ConfirmedAt: task.Mandate.CreatedAt}), nil
}

func workspacePermissions(r domain.Reader, a access, grants []domain.WorkspaceGrant) ([]string, *contextpack.WorktreeTarget, error) {
	var permissions []string
	var target *contextpack.WorktreeTarget
	if tree := a.attempt.Worktree; tree != nil {
		target = &contextpack.WorktreeTarget{Path: tree.Path,
			Instruction: "本轮在此 Git 工作树内修改和验证。完成后直接调用 submit_result，填写摘要及幂等键即可提交当前任务，工作树变更会随提交进入验收。已有原生修改无需重复调用 publish_artifact。用 read_workspace_file 读取工作树文件，用 write_workspace_file 写入完整正文。读取时将这里的 write_grant_id 填入 read_grant_id，写入时沿用 write_grant_id。path 填工作树内的相对路径。"}
	}
	for _, g := range grants {
		if target != nil {
			effective, err := authorizedGrant(r, a, g.ID, true)
			if errors.Is(err, domain.Forbidden) {
				effective, err = authorizedGrant(r, a, g.ID, false)
				effective.GrantInput.Scope = domain.ReadOnly
			}
			if err != nil {
				return nil, nil, err
			}
			g = effective
			if g.ResolvedRoot == target.Path && g.GrantInput.Scope == domain.ReadWrite && (target.WriteGrantID == "" || g.ID < target.WriteGrantID) {
				target.WriteGrantID = g.ID
			}
		}
		permissions = append(permissions, string(g.GrantInput.Scope)+":"+string(g.ID))
	}
	slices.Sort(permissions)
	return permissions, target, nil
}

func (s *Service) prepareCollaborationRun(ctx context.Context, w domain.Wakeup, req *domain.RunRequest, verifying bool) error {
	return s.read(ctx, func(r domain.Reader) error {
		task, err := r.Task(w.Scope, w.TaskID)
		if err != nil {
			return err
		}
		if task.Assignment == nil || task.Mandate == nil || task.Assignment.ID != w.AssignmentID ||
			task.Assignment.MandateID != task.Mandate.ID {
			return domain.PreconditionFailed
		}
		p, err := taskAuthority(r, w.Scope, task)
		if err != nil {
			return err
		}
		req.NetworkMode, err = policyNetworkMode(r, p)
		if err != nil {
			return err
		}
		member, err := r.Member(w.Scope, w.MemberID)
		if err != nil {
			return err
		}
		if verifying {
			work, err := verificationForWake(r, w, task, p, member)
			if err != nil {
				return err
			}
			req.Prompt, err = verificationPrompt(r, w.Scope, task, work.submission, work.tree != nil)
			return err
		}
		d, err := s.delegationForLaunch(r, w, task, p, member)
		if err != nil {
			return err
		}
		if task.Status != domain.TaskOpen || d.Status == "reported" {
			return domain.PreconditionFailed
		}
		text, err := loadTaskPromptText(r, w.Scope, task)
		if err != nil {
			return err
		}
		type directoryContext struct {
			ReadGrantID domain.ID `json:"read_grant_id"`
			Path        string    `json:"path"`
		}
		type directoryWriteContext struct {
			WriteGrantID domain.ID `json:"write_grant_id"`
			ReadGrantID  domain.ID `json:"read_grant_id"`
			Path         string    `json:"path"`
		}
		type childReportContext struct {
			DelegationID domain.ID            `json:"delegation_id"`
			MemberID     domain.ID            `json:"member_id"`
			Report       string               `json:"report"`
			Artifacts    []domain.ArtifactRef `json:"artifacts,omitempty"`
		}
		snapshot := struct {
			TaskID             domain.ID              `json:"task_id"`
			TaskRevision       int64                  `json:"task_revision"`
			DelegationID       domain.ID              `json:"delegation_id,omitempty"`
			Question           string                 `json:"question,omitempty"`
			Artifacts          []domain.ArtifactRef   `json:"artifacts,omitempty"`
			Directory          *directoryContext      `json:"directory_read,omitempty"`
			DirectoryWrite     *directoryWriteContext `json:"directory_write,omitempty"`
			ChildReports       []childReportContext   `json:"child_reports,omitempty"`
			Title              string                 `json:"title,omitempty"`
			Acceptance         string                 `json:"acceptance,omitempty"`
			AcceptanceSourceID domain.ID              `json:"acceptance_source_id,omitempty"`
			Constraints        []domain.ContextFact   `json:"constraints,omitempty"`
		}{TaskID: task.ID, TaskRevision: task.Revision, DelegationID: d.ID, Question: d.Question, Artifacts: d.Artifacts, Title: text.Title, Acceptance: text.Acceptance, AcceptanceSourceID: text.AcceptanceSourceID}
		facts, err := r.ContextFacts(w.Scope, task.ID)
		if err != nil {
			return err
		}
		for _, fact := range facts {
			if fact.TaskRevision == task.Revision && fact.Kind == domain.FactConstraint {
				snapshot.Constraints = append(snapshot.Constraints, fact)
			}
		}
		instruction := "你负责回答本次委派问题。用 read_artifact 读取所列固定版本，用 handback_work 附带任务 ID、委派 ID 和报告交回委派方。"
		if d.DirectoryWrite != nil {
			snapshot.DirectoryWrite = &directoryWriteContext{WriteGrantID: d.ID, ReadGrantID: d.ID, Path: "."}
			instruction += "要读写获准目录中的文件，在 write_workspace_file、edit_workspace_file、delete_workspace_file、rename_workspace_file 中使用 directory_write 的 write_grant_id，或在 list_workspace_directory、read_workspace_file 中使用 read_grant_id，路径均从该目录起算。"
		} else if d.DirectoryRead != nil {
			snapshot.Directory = &directoryContext{ReadGrantID: d.ID, Path: "."}
			instruction += "要查看获准的只读目录，在 list_workspace_directory 或 read_workspace_file 中使用 directory_read 的 read_grant_id，路径从该目录起算。"
		}
		if strings.HasPrefix(w.Reason, delegationReportPrefix) {
			reports, err := r.ChildDelegationReports(w.Scope, d.ID)
			if err != nil {
				return err
			}
			for _, rep := range reports {
				snapshot.ChildReports = append(snapshot.ChildReports, childReportContext{
					DelegationID: rep.DelegationID,
					MemberID:     rep.MemberID,
					Report:       rep.Report,
					Artifacts:    rep.Artifacts,
				})
			}
			instruction += "子委派已交回最新报告，请综合 child_reports（必要时可用 read_artifact 读取其中列出的成果版本），再用 handback_work 附带任务 ID 和委派 ID 交回上级委派方。"
		}
		req.Prompt, err = renderTaskLocalPrompt(instruction, snapshot)
		return err
	})
}

func verificationPrompt(r domain.Reader, scope domain.Scope, task domain.TaskDetails, sub domain.Submission, pinnedCode bool) (string, error) {
	input, err := loadVerificationContext(r, scope, task, sub)
	if err != nil {
		return "", err
	}
	snapshot := struct {
		TaskID       domain.ID            `json:"task_id"`
		TaskRevision int64                `json:"task_revision"`
		SubmissionID domain.ID            `json:"submission_id,omitempty"`
		Summary      string               `json:"summary,omitempty"`
		Artifacts    []domain.ArtifactRef `json:"artifacts,omitempty"`
		verificationContext
	}{TaskID: task.ID, TaskRevision: task.Revision, SubmissionID: sub.ID, Summary: sub.Summary, Artifacts: sub.Artifacts, verificationContext: input}
	instruction := "你负责独立验证此提交。用 read_artifact 读取所列固定版本。返回 next_offset 时，用它作为 offset 并沿用 revision 读完，按 encoding 解码每一页。对照任务说明、验收条件、已确认约束和本版任务补充输入，再用 record_verification 登记结论和证据。"
	if pinnedCode {
		instruction += "当前目录是只读的固定提交。请在该目录运行与验收条件对应的测试，把构建缓存和临时文件写入私有目录。登记通过前必须已取得成功退出的验证命令。依赖缺失或测试无法执行时，如实登记。"
	}
	return renderTaskLocalPrompt(instruction, snapshot)
}

func renderTaskLocalPrompt(instruction string, snapshot any) (string, error) {
	body, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	if size := len(instruction) + 1 + len(body); size > maxPromptBytes {
		return "", &contextpack.BudgetError{Required: size, Limit: maxPromptBytes}
	}
	return instruction + "\n" + string(body), nil
}

func messageOrder(a, b domain.Message) int {
	if a.Sequence < b.Sequence {
		return -1
	}
	if a.Sequence > b.Sequence {
		return 1
	}
	return 0
}

func artifactGrantRevisionPrefix(r domain.Reader, scope domain.Scope, member domain.ID) (string, error) {
	state, err := r.ArtifactGrantState(scope, member)
	if err != nil {
		return "", err
	}
	return "grants:" + hash(state) + ":", nil
}

func skillObservedAt(s domain.SkillSnapshot) time.Time {
	if !s.ObservedAt.IsZero() {
		return s.ObservedAt
	}
	return s.CreatedAt
}
