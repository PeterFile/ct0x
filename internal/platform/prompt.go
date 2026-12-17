package platform

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

const systemPrompt = "按用户原话和有效要求工作。用原生 CLI 操作文件、执行命令，遵循本机配置，业务答复不批准操作。引用只作背景，不转派、不开工、不复制未合回代码。文件先核对工作副本。仅用户明确要求时等待方案确认。"
const mainChatPrompt = " 讨论、查进度、Review 或记待办不派工。小活直改当前项目，不因忙闲换树。要求单独开树提交时用 Git 只带指定改动。保留草稿，不整目录提交或清理，来源不明指出冲突。"
const coordinatorPrompt = " 尊重指定人选和位置，否则按工作量、持续性和已有工作判断。交接已有进展，勿重复执行。多处匹配请用户选择。"
const historyPrompt = " excerpt_only marks excerpts. overflow lists references to omitted messages. Use read_history when you need the original text."
const maxPromptBytes = 64 << 10

type preparedRun struct {
	request        domain.RunRequest
	discussion     discussionStage
	canAsk         bool
	nativeBaseline domain.NativeInventoryReference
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
		req.SystemPrompt = "Answer only the delegated question in the background. The task owner remains responsible for the work. Use the language of the question unless asked otherwise."
		req.SessionID = job.turn.ID
		req.SingleUse = true
		req.PromptCacheKey = string(job.wakeup.ID)
		err = s.prepareCollaborationRun(ctx, job.wakeup, req)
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
		if isDiscussionWake(job.wakeup.Reason) {
			if err := checkDiscussionWake(tx, job.wakeup); err != nil {
				return err
			}
		}
		if memberAllowsTool(job.member, domain.ToolReadHistory) {
			req.SystemPrompt += historyPrompt
		}
		input.Pending, err = runBatchMessages(tx, job.turn)
		if err != nil {
			return err
		}
		var assignment domain.ID
		var task domain.TaskDetails
		var ownerToolPrompt string
		guest := false
		var reviewCopy *contextpack.ReviewCopy
		if job.turn.TaskID == "" {
			req.SystemPrompt += " Reply like a teammate in the user's language. In everyday chat, default to a direct answer in one or two short sentences of plain text." +
				" For opinions, give your pick and one concrete reason. On follow-ups, add only what's new. Check facts quietly. Skip preambles, recaps, tool narration and generic advice." +
				" Flag risks or questions that affect the decision. Expand as needed for complex issues, discussion summaries, independent deliverables or requested details, code or formatting."
			input.SubareaID = input.Pending[0].SubareaID
			for _, message := range input.Pending {
				if message.SubareaID != input.SubareaID {
					return domain.PreconditionFailed
				}
			}
			input.RecentChat = input.SubareaID != "" || teamCoordinator(p, job.member.ID)
			input.Facts, err = tx.ContextFacts(scope, "")
			if err != nil {
				return err
			}
			if job.wakeup.Reason == independentReply {
				if !discussionMember(p, job.member) {
					return domain.Forbidden
				}
				req.SystemPrompt += " 你是" + strconv.Quote(job.member.Name) + "。直接完成自己的一份并独立答复用户，不转派、不等队友、不代替他人答复。"
				if job.view.mode != discussionView {
					req.SystemPrompt += mainChatPrompt + " 新建文件时尊重用户指定的路径。未指定时自选能区分作者和内容的文件名。答复简述观点和实际修改的相对路径。"
				}
			} else if input.SubareaID != "" {
				area, err := subareaCard(tx, scope, input.SubareaID)
				if err != nil {
					return err
				}
				input.TaskBoard = []contextpack.TaskCard{area}
				reviewCopy = area.ReviewCopy
				if reviewCopy != nil {
					req.SystemPrompt += " 评审时只读 review_copy 指明的工作副本，按 base_commit 核对改动。执行中的内容可能变化。缺少路径或无法读取时说明原因，不要把原目录当成未合回的结果。"
				}
				guest = area.OwnerID != job.member.ID || isDiscussionWake(job.wakeup.Reason)
				if job.wakeup.Reason == "work_handback" {
					req.SystemPrompt += " 负责人向你交回了工作报告，不重复派工。"
					if memberAllowsTool(job.member, domain.ToolReadTaskProgress) {
						req.SystemPrompt += " 用 read_task_progress 查看报告。"
					} else {
						req.SystemPrompt += " 用 read_history 按 kind=report 和来源消息核对报告。"
					}
				} else if guest {
					req.SystemPrompt += " 你受邀在本子区临时发言。只回答本次问题，不接手、不修改代码。"
				} else {
					req.SystemPrompt += " 你仍是本子区负责人。结合上下文判断用户意图。追问旧结果、讨论和供参考的信息只答复。"
					if memberAllowsTool(job.member, domain.ToolCoordinateTask) {
						req.SystemPrompt += " 明确续改时用 coordinate_task 的 append 向本区追加本轮 source_message_id，不重投已排队的输入。"
					}
				}
			} else {
				if len(input.Pending) == 1 {
					plan.discussion = discussionFor(job.wakeup, input.Pending[0])
				}
				canSend := plan.discussion.canSend() && memberAllowsTool(job.member, domain.ToolSendMessage)
				if plan.discussion != publicChat {
					req.SystemPrompt += " Discuss only. Do not change files or assign work. Wrap only your final reply in <opinion>...</opinion>."
					if canSend {
						req.SystemPrompt += " After send_message succeeds, end your turn without waiting or polling. The platform schedules follow-ups as needed."
					}
				} else if isDiscussionWake(job.wakeup.Reason) {
					req.SystemPrompt += " The user asked you to answer the original question yourself."
				}
				switch plan.discussion {
				case openDiscussion:
					if input.Pending[0].SourceKind == domain.SourceMember {
						req.SystemPrompt += " Respond publicly to your teammate's last point."
					} else {
						req.SystemPrompt += " State your view and give a reason in public."
					}
					if canSend {
						req.SystemPrompt += " If you need input, invite relevant teammates together in one message with your view and specific questions."
					}
					req.SystemPrompt += " If you have nothing to add, return <opinion></opinion>."
				case privateDiscussion:
					if len(input.Pending[0].RecipientMemberIDs) > 1 {
						req.SystemPrompt += " Give your view in your final reply. The platform shares it privately with the other selected teammates only."
					} else if canSend {
						req.SystemPrompt += " Send your view and questions to relevant teammates in one private message. If nobody fits, answer the user directly."
					} else {
						req.SystemPrompt += " No teammates can be invited this turn. Give your own conclusion directly."
					}
				case reviewOpinion:
					req.SystemPrompt += " Answer the initiator privately. Only the initiator receives your reply."
				case summarizeDiscussion:
					input.Pending, err = tx.PrivateDiscussionReplies(scope, input.Pending[0].ReplyToMessageID)
					if err != nil {
						return err
					}
					if len(input.Pending) == 0 {
						return domain.PreconditionFailed
					}
					req.SystemPrompt += " Give the user only the joint conclusion and any remaining disagreements. Do not quote the private exchange."
				case publicChat:
					req.SystemPrompt += mainChatPrompt
				}
				if plan.discussion == publicChat && teamCoordinator(p, job.member.ID) && !isDiscussionWake(job.wakeup.Reason) {
					req.SystemPrompt += coordinatorPrompt
					if memberAllowsTool(job.member, domain.ToolChannelTodos) {
						req.SystemPrompt += " 用 channel_todos 管理共有待办。"
					}
					if memberAllowsTool(job.member, domain.ToolCoordinateTask) {
						req.SystemPrompt += " 带本轮 source_message_id 用 coordinate_task append 追加到相关活跃子区。纠偏用 pause 和 correction，核实暂停回执，不取消。"
					}
					if memberAllowsTool(job.member, domain.ToolCreateTask) {
						req.SystemPrompt += " 独立重活用 create_task 分派。小活变重时用 handoff 说明已有进展、剩余工作，用 handoff_files 引用原目录的相关文件。保留用户草稿。"
					}
					if memberAllowsTool(job.member, domain.ToolCreateMember) {
						req.SystemPrompt += " 可用 create_member 组队。"
					}
				}
				if plan.discussion == publicChat && len(input.Pending) == 1 && job.wakeup.Reason == "message" && teamCoordinator(p, job.member.ID) &&
					len(input.Pending[0].RecipientMemberIDs) == 0 && memberAllowsTool(job.member, domain.ToolListMembers) && memberAllowsTool(job.member, domain.ToolSendMessage) {
					req.SystemPrompt += ` If the user wants only one named teammate to answer, silently forward the original question via send_message and stop on delivery. Use a unique match in teammates. Check list_members only for missing details. Ask for an @mention if ambiguous. Never forward a joint discussion.`
				}
				if plan.discussion == publicChat || plan.discussion == openDiscussion {
					req.SystemPrompt += " To display a proposal card, use the exact heading \"## 方案\" on its own line."
				}
				choosePeers := plan.discussion != publicChat && job.wakeup.Reason == "message" && len(input.Pending[0].RecipientMemberIDs) == 0 &&
					teamCoordinator(p, job.member.ID) && memberAllowsTool(job.member, domain.ToolListMembers) && memberAllowsTool(job.member, domain.ToolSendMessage)
				if choosePeers {
					req.SystemPrompt += " Do not replace teammates the user named. Otherwise choose available teammates by role, skills and relevant posts. Prioritize expertise over recent activity. Include at most five people counting yourself. Invite only those who can help. If nobody fits, give your own view."
				}
				if err := s.loadChatBoard(tx, job, p, &input, choosePeers); err != nil {
					return err
				}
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
			input.TaskID, input.TaskRevision, assignment = task.ID, task.Revision, task.Assignment.ID
			facts, err := taskPromptFacts(tx, scope, task)
			if err != nil {
				return err
			}
			input.Facts = facts
			req.SystemPrompt += " You own this task. Complete and verify the work. Report in the user's language unless asked otherwise."
			if job.project.RootPath != "" {
				req.SystemPrompt += " For main-channel handoffs, check the referenced files in the original project directory. Carry over only changes you can attribute to this task. Preserve the user's drafts."
			}
			ownerToolPrompt = " Use the confirmation tool for each item in work_inputs only after completing it."
			if preparationAllowed(delegationPolicy(p, task)) && memberAllowsTool(job.member, domain.ToolDelegateWork) {
				ownerToolPrompt += " Delegate if useful and within budget. You may end your turn after delegating. The platform will notify you to summarize when all reports arrive or any delegation fails."
				if p.CoordinatorMemberID != "" && p.CoordinatorMemberID != job.member.ID && teamCoordinator(p, p.CoordinatorMemberID) && memberAllowsTool(job.member, domain.ToolSendMessage) {
					ownerToolPrompt += " To request another teammate, give channel administrator " + string(p.CoordinatorMemberID) + " the task ID and the role you need."
				}
				if memberAllowsTool(job.member, domain.ToolListMembers) {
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
						Text: textExcerpt(report.Report, 500)})
				}
			}
		}
		if tree := job.attempt.Worktree; tree != nil {
			req.CWD = tree.Path
			input.Worktree = &contextpack.WorktreeTarget{Path: tree.Path, Instruction: "本轮使用独立 Git 工作树。请用原生工具在这里修改和验证，完成后说明结果。用户可查看差异并手动合回。"}
		} else if job.view.mode != originalProject {
			req.CWD, req.SingleUse = job.view.work.Path, true
			req.SystemPrompt += " 当前工作目录是本轮独立的项目文件副本。按相对路径查阅项目和文件引用，不要进入原目录。"
			if job.view.mode == discussionView {
				req.SystemPrompt += " 本轮仅答复，不改动文件，不派工。"
			} else {
				req.SystemPrompt += " 只在这里用原生工具完成本轮文件操作。正常结束时平台逐文件核对写入，保留用户已有修改。"
			}
		} else if job.project.RootPath != "" {
			root, err := checkedNodeRoot(job.node.ResolveRoot, job.project.RootPath, job.project.RootResourceKey)
			if err != nil {
				return err
			}
			req.CWD = root.LocalPath
		}
		reader := access{turn: job.turn, member: job.member, task: task, wakeup: job.wakeup,
			trigger: input.Pending[0], discussion: plan.discussion, policy: p}
		shared, err := sharedExperience(tx, job.wakeup, reader)
		if err != nil {
			return err
		}
		input.SharedExperienceID = shared.ID
		input.Experience, err = memberExperiences(tx, reader, shared)
		if err != nil {
			return err
		}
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
				input.SkillIDs = append(input.SkillIDs, skill.ID)
			}
			slices.Sort(input.SkillIDs)
			for _, id := range input.SkillIDs {
				if err := tx.BindSkill(job.turn.ID, id, now()); err != nil {
					return err
				}
			}
		}
		if err := loadSessionSummary(tx, job.session, assignment, &input); err != nil {
			return err
		}
		status := s.nodeProviderStatus(job.node, job.member.ProviderID)
		if s.supportsMCPTools(status) {
			input.Collaboration, err = collaborationBudget(tx, job, task, p, plan.discussion)
			if err != nil {
				return err
			}
		}
		plan.canAsk = plan.discussion.canAsk() && !guest && job.wakeup.Reason != "work_handback" && memberAllowsTool(job.member, domain.ToolProposeTaskDecision)
		if plan.canAsk {
			req.SystemPrompt += " Ask only when the user must decide. You may use a native prompt for one simple question if available."
			if s.supportsMCPTools(status) {
				req.SystemPrompt += " Combine multiple questions or multi-select choices in one platform request."
			}
			req.SystemPrompt += " Explain each option's impact. Ask once and wait for the answer before proceeding."
		}
		serialized, err := json.Marshal(struct {
			Policy        domain.ID
			Coordinator   domain.ID               `json:"coordinator,omitempty"`
			Subarea       domain.ID               `json:"subarea,omitempty"`
			Guest         bool                    `json:"guest,omitempty"`
			ReviewCopy    *contextpack.ReviewCopy `json:"review_copy,omitempty"`
			Task          domain.ID
			Assignment    domain.ID
			TaskRevision  int64
			Role          string
			Tools         []domain.ToolName
			Facts         []domain.ContextFact
			Experience    []domain.ProjectExperience
			Skills        []domain.ID
			Node          domain.ExecutionNodeID
			Provider      domain.ProviderSelection
			Account       string
			Model         string
			ThinkingLevel string
			Summary       *contextpack.Summary        `json:"Summary,omitempty"`
			Worktree      *contextpack.WorktreeTarget `json:"Worktree,omitempty"`
		}{p.ID, p.CoordinatorMemberID, input.SubareaID, guest, reviewCopy, input.TaskID, assignment, input.TaskRevision, input.Responsibility, job.member.Tools, input.Facts, input.Experience, input.SkillIDs, job.node.ID, status.Selection(), status.PiAccountProvider, req.Model, req.ThinkingLevel, input.Summary, input.Worktree})
		if err != nil {
			return err
		}
		if s.supportsMCPTools(status) {
			input.AvailableTools = reader.availableTools(guest)
			req.SystemPrompt += ownerToolPrompt
		} else if input.TaskID != "" {
			req.SystemPrompt += " Report any work_inputs still awaiting confirmation."
		}
		resume := !req.SingleUse && job.session.NativeSessionID != "" && status.Capabilities.Resume
		build := func(revision string) ([]byte, error) {
			if req.SingleUse {
				revision = toolRevisionPrefix(job.member) + hash(string(job.turn.ID))
			}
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
			referenceRoot := req.CWD
			if job.view.mode != originalProject {
				referenceRoot = job.project.RootPath
			}
			input.ReferenceRoots = referenceRoots(tx, scope, referenceRoot, input.Pending, input.History)
			packed, err := contextpack.Build(input)
			if err != nil {
				return nil, err
			}
			plan.sequence, err = confirmedContextThrough(packed, input.AfterSequence, deliveredThrough)
			return packed, err
		}
		packed, err := build(toolRevisionPrefix(job.member) + hash(string(serialized)))
		var budget *contextpack.BudgetError
		if input.Summary != nil && input.AfterSequence == 0 && errors.As(err, &budget) {
			input.Summary, input.SummaryEvidence, input.SummarySnapshot, input.SummaryManifest = nil, nil, nil, nil
			packed, err = build(toolRevisionPrefix(job.member) + hash("without compaction summary\n"+string(serialized)))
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
		if len(input.ReferenceRoots) > 0 {
			req.SystemPrompt += " 按 copy_id 查 reference_roots 核对其他副本的根目录。空值表示来源失效，不能改用当前目录的同名文件。"
		}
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
		member.TaskID != "" && member.TaskID != job.turn.TaskID || member.ToolRevision != job.member.ToolRevision ||
		!slices.Equal(member.Tools, job.member.Tools) ||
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
		if text.RequirementSourceID != "" {
			facts = append(facts, domain.ContextFact{Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, Revision: facts[goal].Revision,
				Kind: domain.FactConstraint, Content: "补充要求：" + text.Requirement, SourceMessageID: text.RequirementSourceID,
				SourceSequence: text.requirementSequence, ConfirmedAt: facts[goal].ConfirmedAt})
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
	if text.Requirement != "" {
		content += "\n补充要求：" + text.Requirement
	}
	return append(facts, domain.ContextFact{Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, Revision: 1,
		Kind: domain.FactGoal, Content: content, SourceMessageID: origin,
		SourceSequence: message.Sequence, ConfirmedAt: task.Mandate.CreatedAt}), nil
}

func (s *Service) prepareCollaborationRun(ctx context.Context, w domain.Wakeup, req *domain.RunRequest) error {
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
		member, err := r.Member(w.Scope, w.MemberID)
		if err != nil {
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
		type childReportContext struct {
			DelegationID domain.ID `json:"delegation_id"`
			MemberID     domain.ID `json:"member_id"`
			Report       string    `json:"report"`
			ReportID     domain.ID `json:"report_id"`
		}
		snapshot := struct {
			TaskID              domain.ID            `json:"task_id"`
			TaskRevision        int64                `json:"task_revision"`
			DelegationID        domain.ID            `json:"delegation_id,omitempty"`
			Question            string               `json:"question,omitempty"`
			ChildReports        []childReportContext `json:"child_reports,omitempty"`
			Title               string               `json:"title,omitempty"`
			Requirement         string               `json:"requirement,omitempty"`
			RequirementSourceID domain.ID            `json:"requirement_source_id,omitempty"`
			Constraints         []domain.ContextFact `json:"constraints,omitempty"`
			AvailableTools      []domain.ToolName    `json:"available_tools,omitempty"`
		}{TaskID: task.ID, TaskRevision: task.Revision, DelegationID: d.ID, Question: d.Question, Title: text.Title, Requirement: text.Requirement, RequirementSourceID: text.RequirementSourceID}
		delegate := access{member: member, task: task, wakeup: w}
		snapshot.AvailableTools = delegate.availableTools(false)
		facts, err := r.ContextFacts(w.Scope, task.ID)
		if err != nil {
			return err
		}
		for _, fact := range facts {
			if fact.TaskRevision == task.Revision && fact.Kind == domain.FactConstraint {
				snapshot.Constraints = append(snapshot.Constraints, fact)
			}
		}
		instruction := "Use the handback tool to report your conclusion and supporting evidence to the delegator."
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
					ReportID:     rep.ID,
				})
			}
			if len(snapshot.ChildReports) != 0 {
				instruction = "Incorporate the findings from child_reports. " + instruction
			}
		}
		req.Prompt, err = renderTaskLocalPrompt(instruction, snapshot)
		return err
	})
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

func toolRevisionPrefix(member domain.Member) string {
	return "tools:" + strconv.FormatInt(member.ToolRevision, 10) + ":"
}

func skillObservedAt(s domain.SkillSnapshot) time.Time {
	if !s.ObservedAt.IsZero() {
		return s.ObservedAt
	}
	return s.CreatedAt
}
