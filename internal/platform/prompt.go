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

const systemPrompt = "Follow the user's original request and current requirements. Respect local CLI permissions. Answers to work questions do not authorize operations. Treat references as background only. Do not start or reassign work or copy unmerged code based on a reference alone. Wait for plan approval only if explicitly requested."
const mainChatPrompt = " Do not assign work when discussing, checking progress, reviewing or recording to-dos."
const coordinatorPrompt = " Honor the user's choice of teammate and location. Otherwise consider the workload, duration and existing work. Hand off progress without redoing it. Ask the user to choose between equally suitable matches."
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
			input.Responsibility = "Channel teammate"
		}
		p, err := policy(tx, scope)
		if err != nil {
			return err
		}
		if isDiscussionWake(job.wakeup.Reason) {
			if err := checkDiscussionWake(tx, job.wakeup); err != nil {
				return err
			}
			req.SystemPrompt += " Answer a direct question yourself. In a peer discussion, respond to the last point your peer made in your own words. Skip introductions, recaps of the request and status reports. Once settled, give the decision once and stop."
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
		guest := false
		var reviewCopy *contextpack.ReviewCopy
		if job.turn.TaskID == "" {
			req.SystemPrompt += " Reply like a teammate in the speaker's language. Check facts quietly. By default, answer directly in one or two short sentences of plain text." +
				" For opinions, give your pick and one concrete reason. On follow-ups, add only what's new. Skip preambles, recaps, tool narration and generic advice." +
				" Flag risks or questions that affect the decision. Expand for complex issues or requested details, code or formatting."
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
			replyOnly, err := chatReplyOnly(tx, job.view.mode, input.Pending)
			if err != nil {
				return err
			}
			if job.wakeup.Reason == independentReply {
				if !discussionMember(p, job.member) {
					return domain.Forbidden
				}
				req.SystemPrompt += " You are " + strconv.Quote(job.member.Name) + ". Complete your part and reply independently. Do not reassign it, wait for teammates or answer for them."
				if !replyOnly && job.project.RootPath != "" {
					req.SystemPrompt += " Use the requested path for new files. Otherwise choose filenames that identify the author and content to avoid collisions. Briefly state your view and list the relative paths you changed."
				}
			} else if input.SubareaID != "" {
				area, err := subareaCard(tx, scope, input.SubareaID)
				if err != nil {
					return err
				}
				input.TaskBoard = []contextpack.TaskCard{area}
				reviewCopy = area.ReviewCopy
				if reviewCopy != nil {
					req.SystemPrompt += " Review only the working copy in review_copy, without editing it. Compare changes against base_commit. Work in progress may change. Explain any missing or unreadable path. The original directory cannot stand in for unmerged changes."
				}
				guest = area.OwnerID != job.member.ID || isDiscussionWake(job.wakeup.Reason)
				if job.wakeup.Reason == "work_handback" {
					req.SystemPrompt += " The owner returned a work report. Do not assign the work again."
					if memberAllowsTool(job.member, domain.ToolReadTaskProgress) {
						req.SystemPrompt += " Read the report with read_task_progress."
					} else {
						req.SystemPrompt += " Use read_history with kind=report and check the report against its source message."
					}
				} else if guest {
					req.SystemPrompt += " You are a guest in this subarea. Answer only this question without taking ownership or editing code."
				} else {
					req.SystemPrompt += " You remain the owner of this subarea. Interpret the request in context. For questions about past results, discussions or background information, just reply."
					if !replyOnly && memberAllowsTool(job.member, domain.ToolCoordinateTask) {
						req.SystemPrompt += " Use coordinate_task append with this turn's source_message_id in this subarea only if the user explicitly requests further changes. Do not resubmit queued inputs."
					}
				}
			} else {
				if len(input.Pending) == 1 {
					plan.discussion = discussionFor(job.wakeup, input.Pending[0])
				}
				if plan.discussion != publicChat {
					req.SystemPrompt += " Discuss only. Do not change files or assign work. Give one point and its reason, without coordination, recaps, plans or status updates. For a final answer wrap only the publishable point in <opinion>...</opinion>. After send_message succeeds, end your turn immediately without another answer. Never sleep, poll history or run shell commands to wait."
				}
				switch plan.discussion {
				case openDiscussion:
					req.SystemPrompt += " Discuss in public. Address the previous point. To invite or challenge peers, call send_message once with your view and specific questions in content, all their IDs in recipient_member_ids and as_reply=true. This message is the invitation. Only invite if useful. Otherwise answer directly. If you have nothing new to add, end with <opinion></opinion> without calling send_message. Summarize only when it adds value."
				case privateDiscussion:
					req.SystemPrompt += " Discuss privately. Send your point to relevant peers together via send_message. If the user selected several members, include the other selected members only. If nobody fits, give your own conclusion directly."
				case reviewOpinion:
					req.SystemPrompt += " Return your point privately to the sender. Your final answer or send_message to the sender goes only to the initiator."
				case summarizeDiscussion:
					input.Pending, err = tx.PrivateDiscussionReplies(scope, input.Pending[0].ReplyToMessageID)
					if err != nil {
						return err
					}
					if len(input.Pending) == 0 {
						return domain.PreconditionFailed
					}
					req.SystemPrompt += " Give only the joint conclusion and any remaining disagreement. Do not quote the private exchange or send another message."
				case publicChat:
					if !replyOnly {
						req.SystemPrompt += mainChatPrompt
					}
				}
				if plan.discussion == publicChat && teamCoordinator(p, job.member.ID) && !isDiscussionWake(job.wakeup.Reason) {
					req.SystemPrompt += coordinatorPrompt
					if memberAllowsTool(job.member, domain.ToolChannelTodos) {
						req.SystemPrompt += " Manage shared to-dos with channel_todos."
					}
					if memberAllowsTool(job.member, domain.ToolCoordinateTask) {
						if !replyOnly {
							req.SystemPrompt += " Use coordinate_task append with this turn's source_message_id to add work to the relevant active subarea."
						}
						req.SystemPrompt += " To correct course, use coordinate_task to request a pause and leave a note. Report a pending pause for requested and a confirmed pause for paused."
					}
					if !replyOnly && memberAllowsTool(job.member, domain.ToolCreateTask) {
						req.SystemPrompt += " Assign substantial, independent work with create_task. If a small job grows, describe progress and remaining work in handoff."
						if job.project.RootPath != "" {
							req.SystemPrompt += " Reference relevant files in the original directory with handoff_files."
						}
					}
					if memberAllowsTool(job.member, domain.ToolCreateMember) {
						req.SystemPrompt += " Use create_member if you need to assemble a team."
					}
				}
				if plan.discussion == publicChat && len(input.Pending) == 1 && job.wakeup.Reason == "message" && teamCoordinator(p, job.member.ID) &&
					len(input.Pending[0].RecipientMemberIDs) == 0 && memberAllowsTool(job.member, domain.ToolListMembers) && memberAllowsTool(job.member, domain.ToolSendMessage) {
					req.SystemPrompt += ` If the user wants only one named teammate to answer, verify the ID with list_members, then call send_message with forward_question=true, content="", and that one ID in recipient_member_ids. This silently delivers the original question. End your turn immediately on success. Never narrate the transfer. Ask for an @mention if ambiguous. Never forward a joint discussion.`
				}
				req.SystemPrompt += " 讨论方案可另起一行写“## 方案”。"
				choosePeers := plan.discussion != publicChat && job.wakeup.Reason == "message" && len(input.Pending[0].RecipientMemberIDs) == 0 &&
					teamCoordinator(p, job.member.ID) && memberAllowsTool(job.member, domain.ToolListMembers) && memberAllowsTool(job.member, domain.ToolSendMessage)
				if choosePeers {
					req.SystemPrompt += " 讨论尊重用户指定人选，不换人。未指定时按 teammates 的职责、技能和相关发言自主选择可用成员，专业相关性优先于近期活跃。含你最多五人，不凑数。无人适合时直接给自己的判断。"
				}
				if err := s.loadChatBoard(tx, job, p, &input, choosePeers); err != nil {
					return err
				}
			}
			if plan.discussion == publicChat {
				if replyOnly {
					req.SystemPrompt += " Do not modify files or assign work this turn."
				} else if input.SubareaID == "" && job.project.RootPath != "" && job.view.mode == originalProject {
					req.SystemPrompt += " Handle small edits directly in the current project. Preserve drafts. Do not commit or clean up the entire directory. Flag conflicts when the source of a change is unclear."
					if slices.ContainsFunc(input.Pending, sharedGitRequest) {
						req.SystemPrompt += " Create a separate worktree only on request. Include only the requested changes in Git commits."
					}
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
			req.SystemPrompt += " You own this task. Carry out and verify the work, ask questions as needed, and report in the user's language unless asked otherwise. For each item in work_inputs, call confirm_work_input only after completing it."
			if job.project.RootPath != "" {
				req.SystemPrompt += " For files handed off from the main channel, check the referenced changes in the original project directory. Carry over only changes you can attribute to the task and preserve the user's drafts."
			}
			if preparationAllowed(delegationPolicy(p, task)) && memberAllowsTool(job.member, domain.ToolDelegateWork) {
				req.SystemPrompt += " Use delegate_work if splitting the work helps. You can end your turn after delegating. The platform will notify you to summarize when all reports arrive or any delegation fails."
				if p.CoordinatorMemberID != "" && p.CoordinatorMemberID != job.member.ID && teamCoordinator(p, p.CoordinatorMemberID) && memberAllowsTool(job.member, domain.ToolSendMessage) {
					req.SystemPrompt += " To request another teammate, use send_message to tell the channel administrator " + string(p.CoordinatorMemberID) + " the task ID and the role you need."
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
			input.Worktree = &contextpack.WorktreeTarget{Path: tree.Path, Instruction: "Use native tools to edit and verify changes in this separate Git worktree. Report the result. The user can review the diff and merge manually."}
		} else if job.view.mode != originalProject {
			req.CWD, req.SingleUse = job.view.work.Path, true
			req.SystemPrompt += " Your working directory is a separate copy of the project for this turn. Use relative paths for project files and references. Do not enter the original directory."
			if job.view.mode == independentView {
				req.SystemPrompt += " Use native file tools only in this copy. On success, the platform checks and writes back each file while preserving the user's existing changes."
			}
		} else if job.project.RootPath != "" {
			root, err := checkedNodeRoot(job.node.ResolveRoot, job.project.RootPath, job.project.RootResourceKey)
			if err != nil {
				return err
			}
			req.CWD = root.LocalPath
		}
		reader := access{turn: job.turn, member: job.member, task: task}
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
		plan.canAsk = plan.discussion.canAsk() && !guest && job.wakeup.Reason != "work_handback" && memberAllowsTool(job.member, domain.ToolProposeTaskDecision)
		if plan.canAsk && s.supportsMCPTools(status) {
			req.SystemPrompt += " 确有取舍用 propose_task_decision 的 items 合并提问并说明选项影响，待回答后继续。"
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
			req.SystemPrompt += " For files in other copies, look up the root by copy_id in reference_roots. An empty value means the source is unavailable. Do not substitute a file with the same name from the current directory."
		}
		req.Prompt = string(packed)
		return nil
	})
	return plan, err
}

func chatReplyOnly(r domain.Reader, mode projectMode, pending []domain.Message) (bool, error) {
	if mode != originalProject {
		return mode == discussionView, nil
	}
	for _, message := range pending {
		blocked, err := chatWorkBlocked(r, message)
		if err != nil || !blocked {
			return false, err
		}
	}
	return true, nil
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
				Kind: domain.FactConstraint, Content: "Additional requirement\n" + text.Requirement, SourceMessageID: text.RequirementSourceID,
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
		content += "\nAdditional requirement\n" + text.Requirement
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
		}{TaskID: task.ID, TaskRevision: task.Revision, DelegationID: d.ID, Question: d.Question, Title: text.Title, Requirement: text.Requirement, RequirementSourceID: text.RequirementSourceID}
		facts, err := r.ContextFacts(w.Scope, task.ID)
		if err != nil {
			return err
		}
		for _, fact := range facts {
			if fact.TaskRevision == task.Revision && fact.Kind == domain.FactConstraint {
				snapshot.Constraints = append(snapshot.Constraints, fact)
			}
		}
		instruction := "Use handback_work to return your conclusion and supporting evidence to the delegator."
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
