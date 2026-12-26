package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) memoryProposalCurrent(r domain.Reader, a access) (bool, error) {
	t := a.turn
	session, err := r.MemberSession(t.Scope, t.MemberID, "")
	if err != nil {
		return false, err
	}
	if session.ID != t.SessionID || session.ArchivedAt != nil || t.CancelRequestedAt != nil ||
		t.AcceptedAt != nil && session.NativeSessionID != t.AcceptedNativeID {
		return false, nil
	}
	revision := strings.TrimPrefix(session.ContextRevision, "compacted:")
	if (t.AcceptedAt != nil || revision != "") && !strings.HasPrefix(revision, toolRevisionPrefix(a.member)) {
		return false, nil
	}
	project, err := r.Project(t.ProjectID)
	if err != nil {
		return false, err
	}
	channel, err := r.Channel(t.Scope)
	if err != nil {
		return false, err
	}
	bot, err := r.Bot(a.member.BotID)
	if err != nil {
		return false, err
	}
	node := s.nodes[project.NodeID]
	return project.ArchivedAt == nil && channel.ArchivedAt == nil && bot.WorkspaceID == project.WorkspaceID &&
		node != nil && s.supportsMCPTools(s.nodeProviderStatus(node, session.ProviderID)), nil
}

func (s *Service) proposeMemory(ctx context.Context, id domain.ExecutionIdentity, call domain.MemberCall) (domain.ToolProposeMemoryResult, error) {
	in, ok := call.Input.(domain.ToolProposeMemoryInput)
	if !ok || in.IdempotencyKey == "" {
		return domain.ToolProposeMemoryResult{}, domain.Invalid
	}
	var a access
	return commitMutation(ctx, s, memberIdempotency(id, call, hash(in.IdempotencyKey)), func(tx domain.Transaction) error {
		var err error
		a, err = memberAccess(tx, id, call.Name)
		if err != nil {
			return err
		}
		current, err := s.memoryProposalCurrent(tx, a)
		if err != nil {
			return err
		}
		if !current {
			return domain.Forbidden
		}
		return nil
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.ToolProposeMemoryResult, error) {
		if strings.Contains(in.Content, id.ClaimToken) || strings.Contains(in.Source, id.ClaimToken) {
			return domain.ToolProposeMemoryResult{}, domain.Problem{Code: domain.Invalid, Message: "候选记忆和出处不能含有运行凭据"}
		}
		c := domain.MemoryCandidate{
			MemorySource: domain.MemorySource{
				CandidateID: newID(), ProjectID: a.turn.ProjectID, ChannelID: a.turn.ChannelID,
				MemberID: a.member.ID, TurnID: a.turn.ID, MessageID: a.trigger.ID, Source: in.Source, CreatedAt: now(),
			},
			BotID: a.member.BotID, Content: in.Content, Status: domain.MemoryCandidatePending,
		}
		if err := tx.InsertMemoryCandidate(c); err != nil {
			return domain.ToolProposeMemoryResult{}, err
		}
		emit(events, domain.EventBot, domain.Scope{}, c.BotID)
		return domain.ToolProposeMemoryResult{CandidateID: c.CandidateID, Status: c.Status}, nil
	})
}
