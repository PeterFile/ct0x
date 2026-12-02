package platform

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

const systemPrompt = "你是 Agent Workspace 的协作成员。仅使用本轮授权的范围、资料和工具。以最新有效事实与任务约束为准。未经用户授权，不得开工或扩大权限。用户接纳前，交付和验证均不表示任务已完成。"

type preparedRun struct {
	request    domain.RunRequest
	sequence   int64
	revision   string
	workInputs []domain.ID
}

func (s *Service) prepareRun(ctx context.Context, job run) (plan preparedRun, err error) {
	req := &plan.request
	*req = domain.RunRequest{ProviderID: job.member.ProviderID, Model: job.member.Model, ThinkingLevel: job.member.ThinkingLevel,
		SessionID: job.session.ID, PromptCacheKey: string(job.session.ID), SystemPrompt: systemPrompt, ClaimToken: job.turn.ClaimToken, Trust: domain.TrustedLocal}
	if s.cfg.MCPURL != "" {
		req.MCPURL, req.MCPToken = s.cfg.MCPURL, job.turn.ClaimToken
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		scope := job.turn.Scope
		input := contextpack.Input{Scope: scope, Responsibility: job.member.Role, MaxBytes: 64 << 10}
		if strings.TrimSpace(input.Responsibility) == "" {
			input.Responsibility = "频道协作成员"
		}
		p, err := policy(tx, scope)
		if err != nil {
			return err
		}
		for _, g := range job.grants {
			input.Permissions = append(input.Permissions, string(g.GrantInput.Scope)+":"+string(g.ID))
		}
		slices.Sort(input.Permissions)
		input.ThreadState, err = tx.ThreadState(scope, "")
		if err != nil {
			return err
		}
		var assignment domain.ID
		var artifactRefs []domain.ArtifactRef
		if job.wakeup.TaskID != "" {
			task, err := tx.Task(scope, job.wakeup.TaskID)
			if err != nil {
				return err
			}
			if task.Mandate == nil || task.Assignment == nil || task.Assignment.ID != job.wakeup.AssignmentID ||
				(job.attempt.ID != "" && job.attempt.TaskRevision != task.Revision) {
				return domain.PreconditionFailed
			}
			artifactRefs, err = readyDependencies(tx, events, scope, task, job.member.ID)
			if err != nil {
				return err
			}
			input.TaskID, input.TaskRevision, assignment = task.ID, task.Revision, task.Assignment.ID
			facts, err := tx.ThreadState(scope, task.ID)
			if err != nil {
				return err
			}
			origin := task.Mandate.OriginMessageID
			if origin != "" && task.Mandate.ThreadID == scope.ThreadID && !slices.ContainsFunc(facts, func(f domain.ThreadFact) bool { return f.Kind == domain.ThreadGoal }) {
				message, err := tx.Message(scope, origin)
				if err != nil {
					return err
				}
				facts = append(facts, domain.ThreadFact{Scope: scope, TaskID: task.ID, TaskRevision: task.Revision, Revision: 1,
					Kind: domain.ThreadGoal, Content: task.Title + "\n" + task.Description + "\n验收条件：" + task.Acceptance, SourceMessageID: origin,
					SourceSequence: message.Sequence, ConfirmedAt: task.Mandate.CreatedAt})
			}
			input.ThreadState = append(input.ThreadState, facts...)
		}
		experiences, err := tx.Experiences(scope, "", domain.PageQuery{Limit: 12})
		if err != nil {
			return err
		}
		input.Experience = experiences.Items
		shared, err := sharedExperience(tx, job.wakeup)
		if err != nil {
			return err
		}
		if shared.ID != "" {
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
		var skillIDs []domain.ID
		if len(job.member.Skills) != 0 {
			selected := make(map[string]domain.SkillSnapshot)
			for q := (domain.PageQuery{Limit: 100}); ; {
				page, err := tx.Skills(scope, "", q)
				if err != nil {
					return err
				}
				for _, skill := range page.Items {
					if !slices.Contains(job.member.Skills, string(skill.ID)) && (!slices.Contains(job.member.Skills, skill.Name) || skill.Conflict) {
						continue
					}
					prev := selected[skill.SourceURI]
					if prev.ID == "" || prev.CreatedAt.Before(skill.CreatedAt) || slices.Contains(job.member.Skills, string(skill.ID)) {
						selected[skill.SourceURI] = skill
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
		input.Summary, input.SummaryEvidence, err = sessionSummary(tx, job.session)
		if err != nil {
			return err
		}
		serialized, err := json.Marshal(struct {
			Policy        domain.ID
			Task          domain.ID
			Assignment    domain.ID
			TaskRevision  int64
			Role          string
			Tools         []domain.ToolName
			Permissions   []string
			Facts         []domain.ThreadFact
			Experience    []domain.ProjectExperience
			Skills        []domain.ID
			Model         string
			ThinkingLevel string
			ArtifactReads []domain.ArtifactReadReference `json:"ArtifactReads,omitempty"`
			Summary       *contextpack.Summary           `json:"Summary,omitempty"`
		}{p.ID, input.TaskID, assignment, input.TaskRevision, input.Responsibility, job.member.Tools, input.Permissions, input.ThreadState, input.Experience, skillIDs, req.Model, req.ThinkingLevel, input.ArtifactReads, input.Summary})
		if err != nil {
			return err
		}
		plan.revision = hash(string(serialized))
		if job.session.NativeSessionID != "" && s.providerStatus(job.member.ProviderID).Capabilities.Resume {
			switch job.session.ContextRevision {
			case plan.revision:
				req.NativeSessionID = job.session.NativeSessionID
				input.AfterSequence = job.session.DeliveredThroughSequence
			case "compacted:" + plan.revision:
				req.NativeSessionID = job.session.NativeSessionID
			}
		}
		delivery, err := tx.Delivery(scope, job.turn.DeliveryID)
		if err != nil {
			return err
		}
		trigger, err := tx.Message(scope, delivery.MessageID)
		if err != nil {
			return err
		}
		input.Pending = []domain.Message{trigger}
		plan.sequence = max(trigger.Sequence, input.AfterSequence)
		if input.Summary != nil {
			plan.sequence = max(plan.sequence, input.Summary.CoverageAnchor.Sequence)
		}
		pending := map[domain.ID]bool{trigger.ID: true}
		if input.TaskID != "" && job.attempt.ID != "" {
			work, err := tx.WorkInputs(scope, input.TaskID, domain.PageQuery{Limit: 32})
			if err != nil {
				return err
			}
			for _, item := range work.Items {
				if item.Status != "pending" || item.AssignmentID != assignment || item.TaskRevision != input.TaskRevision || item.SourceMessageID == "" {
					continue
				}
				plan.workInputs = append(plan.workInputs, item.ID)
				if pending[item.SourceMessageID] {
					continue
				}
				m, err := tx.Message(scope, item.SourceMessageID)
				if err != nil {
					return err
				}
				pending[m.ID] = true
				input.Pending = append(input.Pending, m)
				plan.sequence = max(plan.sequence, m.Sequence)
			}
		}
		slices.SortFunc(input.Pending, messageOrder)
		page, err := tx.History(scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 50}})
		if err != nil {
			return err
		}
		for _, m := range page.Items {
			if m.Sequence <= input.AfterSequence || pending[m.ID] {
				continue
			}
			input.History = append(input.History, m)
			plan.sequence = max(plan.sequence, m.Sequence)
		}
		slices.Reverse(input.History)
		packed, err := contextpack.Build(input)
		req.Prompt = string(packed)
		return err
	})
	return plan, err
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
