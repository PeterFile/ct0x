package platform

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

var staleRelay = domain.Problem{Code: domain.PreconditionFailed, Message: "接力人员、权限或执行条件已变化，请重新核对分工"}
var clarifyRelay = domain.Problem{Code: domain.Invalid, Message: "未能确认完整分工。请用「按职责分工，姓名：任务 → 姓名：任务」写明每位同事和任务。"}

var relaySharedMaterial = regexp.MustCompile(`(?i)` + handoffShared)

const relayProposal = "请核对接力分工"

func relayIntent(text string) string {
	return routeIdentity(strings.Join(strings.Fields(strings.TrimRight(strings.TrimSpace(text), "。.")), " "))
}

func relayWorkKey(tasks []domain.RelayTask) string {
	entries := make([][4]string, len(tasks))
	for i, t := range tasks {
		entries[i] = [4]string{string(t.RecipientID), relayIntent(t.Content), t.Input, t.Output}
	}
	return routeIdentity(entries)
}

func relaySource(c domain.DirectChat, m domain.Message) bool {
	return !c.Handoff && c.Branch == nil && !c.ReadOnly && c.OwnerID == domain.LocalUser && c.ID == m.DirectChatID &&
		m.SourceKind == domain.SourceUser && m.SenderID == c.OwnerID && m.InheritedAuthor == "" && m.ReplyToMessageID == "" &&
		!strings.ContainsAny(m.Content, handoffBreaks) && !reportedBotRequest(m.Content) && !withheldHandoff.MatchString(m.Content) &&
		!discussedHandoff.MatchString(m.Content) && publicHandoffText(m.Content) == m.Content
}

func relayRoster(r domain.Reader, c domain.DirectChat, m domain.Message) ([]domain.RelayTask, error) {
	if !relaySource(c, m) {
		return nil, clarifyRelay
	}
	entries, err := r.RelayRoster(c.BotID)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		entries[i] = publicRosterEntry(e)
	}
	tasks, ok, err := relayAssignments(m.Content, entries)
	if err != nil {
		return nil, err
	}
	policy := discussionPolicy(domain.Policy{})
	if !ok || len(tasks) == 0 || len(tasks) > delegationLimit(policy) || len(tasks) > maxRootTurns(policy) || maxDelegationDepth(policy) < 1 {
		return nil, clarifyRelay
	}
	if len(tasks) == 1 && tasks[0].Output == "" && relaySharedMaterial.MatchString(m.Content) {
		return nil, clarifyRelay
	}
	outputs := make(map[string]bool)
	for i, task := range tasks {
		if task.Output != "" {
			if !relayFileName(task.Output) || outputs[task.Output] {
				return nil, clarifyRelay
			}
			outputs[task.Output] = true
		}
		if i == 0 && task.Input != "" || i > 0 && (task.Input == "" || task.Input != tasks[i-1].Output) || len(tasks) > 1 && task.Output == "" {
			return nil, clarifyRelay
		}
		if task.RecipientID == "" || task.RecipientID == c.BotID || task.Content == "" || !strings.Contains(m.Content, task.Content) ||
			reportedBotRequest(task.Content) || withheldHandoff.MatchString(task.Content) || discussedHandoff.MatchString(task.Content) ||
			publicHandoffText(task.Content) != task.Content || publicHandoffText(task.PublicRole) != task.PublicRole {
			return nil, clarifyRelay
		}
	}
	return tasks, nil
}

func relayStepHandoff(c domain.DirectChat, id domain.ID, task domain.RelayTask) domain.BotHandoff {
	return domain.BotHandoff{SourceChatID: c.ID, SenderID: c.BotID, State: domain.HandoffPending,
		HandoffPreview: domain.HandoffPreview{ID: id, RecipientID: task.RecipientID, RecipientName: task.RecipientName, Content: task.Content}}
}

func relayChatInput(c domain.DirectChat, task domain.RelayTask) domain.DirectChatInput {
	return domain.DirectChatInput{BotID: task.RecipientID, ProjectID: c.ProjectID, Title: textExcerpt("接力 · "+c.BotName+" → "+task.RecipientName, 120)}
}

func (s *Service) relayGrant(ctx context.Context, r domain.Reader, c domain.DirectChat, p domain.BotRelay, source domain.Message, checkBudget bool) (string, error) {
	if p.ID != source.ID || p.ChatID != c.ID || p.SenderID != c.BotID || p.Intent != relayIntent(source.Content) || p.Work != relayWorkKey(p.Tasks) ||
		!p.CreatedAt.Equal(source.CreatedAt) || c.NodeID != s.defaultNode || len(p.Dispatches) > len(p.Tasks) {
		return "", staleRelay
	}
	sender, err := r.Bot(c.BotID)
	if err != nil {
		return "", err
	}
	if !sender.Primary || sender.WorkspaceID != c.WorkspaceID || sender.Name != c.BotName {
		return "", staleRelay
	}
	primary, account, err := r.RelayVersions(c.WorkspaceID, sender.ProviderID)
	if err != nil {
		return "", err
	}
	authority := []any{"relay-v1", p.ChatID, p.ID, p.ProposalID, p.SenderID, source.Content, p.CreatedAt, p.Tasks, primary, account}
	for _, task := range p.Tasks {
		input := relayChatInput(c, task)
		target, err := s.newDirectTarget(r, input)
		if err != nil {
			return "", err
		}
		delivery := newDirectChat(input, target)
		a, err := s.directAdmissionFor(ctx, r, delivery, p.ID, false, task.Output != "")
		if err != nil {
			return "", err
		}
		h := relayStepHandoff(c, p.ID, task)
		_, grant, err := handoffGrant(r, c, h, a)
		if err != nil {
			return "", err
		}
		_, version, err := r.RelayVersions(c.WorkspaceID, a.route.ProviderID)
		if err != nil {
			return "", err
		}
		if checkBudget {
			if _, err := directBudget(r, c.ProjectID, a.route, now()); err != nil {
				return "", err
			}
		}
		authority = append(authority, grant, version)
	}
	return routeIdentity(authority), nil
}

func (s *Service) checkRelay(ctx context.Context, r domain.Reader, c domain.DirectChat, p domain.BotRelay) error {
	source, err := r.DirectMessage(c.ID, p.ID)
	if err != nil {
		return err
	}
	proposal, err := r.DirectMessage(c.ID, p.ProposalID)
	if err != nil {
		return err
	}
	if proposal.SourceKind != domain.SourcePlatform || proposal.SenderID != domain.Platform || proposal.InheritedAuthor != "" ||
		proposal.RelayID != p.ID || proposal.ReplyToMessageID != p.ID || proposal.Content != relayProposal || proposal.Sequence <= source.Sequence {
		return staleRelay
	}
	files, err := r.DirectMessageFiles(c.ID, p.ID)
	if err != nil {
		return err
	}
	tasks, err := relayRoster(r, c, source)
	if err != nil || len(files) != 0 || !slices.Equal(tasks, p.Tasks) {
		return staleRelay
	}
	grant, err := s.relayGrant(ctx, r, c, p, source, false)
	if err != nil || grant != p.Grant {
		return staleRelay
	}
	if (p.State == "pending" || p.State == "running") && !now().Before(p.CreatedAt.Add(rootBudgetRunTime)) {
		return staleRelay
	}
	return nil
}
