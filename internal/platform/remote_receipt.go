package platform

import (
	"context"
	"encoding/json"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func (s *Service) ReadReceipt(ctx context.Context, q domain.ReceiptQuery, m domain.Mutation) (json.RawMessage, error) {
	if (q.Operation == "create_team_group" || q.Operation == "add_team_member" || q.TeamHostID != "") && (remote.DeviceID(ctx) == "" || !remote.WorkspaceAccess(ctx)) {
		return nil, domain.Forbidden
	}
	op, id := q.Operation, q.TargetID
	switch q.Operation {
	case "create_project", "create_subarea", "apply_worktree", "configure_provider_connection":
		if remote.DeviceID(ctx) != "" {
			return nil, domain.Forbidden
		}
		switch q.Operation {
		case "create_project":
			if q.Scope != (domain.Scope{}) || q.TargetID != "" {
				return nil, domain.Forbidden
			}
			id = "workspace"
		case "create_subarea":
			id = q.ChannelID
		case "apply_worktree":
			if q.TargetID == "" {
				return nil, domain.Invalid
			}
			op += ":" + string(q.TargetID)
			id = q.ProjectID
		}
	case messageRouteOperation, "create_task", "start_terminal", "add_team_member":
		id = q.ChannelID
	case "start_attempt", "pause_task", "resume_task", "cancel_task", "cancel_terminal", "reconcile_terminal":
		if q.TargetID == "" {
			return nil, domain.Invalid
		}
		op += ":" + string(q.TargetID)
		id = q.ChannelID
	case "set_conversation_pin":
		if id == "" {
			id = q.ChannelID
		}
	case "create_chat_branch", "create_team_group":
		id = "workspace"
	case "mark_inbox_read":
		id = domain.LocalUser
	case "answer_decision", "open_primary_chat", "read_direct_chat", "send_direct_message":
	default:
		return nil, domain.Forbidden
	}
	record := localMutation(op, id, m)
	if id == "" || !validIdempotency(record) {
		return nil, domain.Invalid
	}
	return view(ctx, s, func(r domain.Reader) (json.RawMessage, error) {
		prior, err := r.Idempotency(record)
		if err != nil {
			return nil, err
		}
		if prior == nil || len(prior.Result) == 0 || string(prior.Result) == "null" {
			return nil, domain.NotFound
		}
		if err := s.checkReceipt(r, q, prior.Result); err != nil {
			return nil, err
		}
		return prior.Result, nil
	})
}

func (s *Service) checkReceipt(r domain.Reader, q domain.ReceiptQuery, result json.RawMessage) error {
	switch q.Operation {
	case "create_team_group", "add_team_member":
		return s.checkTeamGroupReceipt(r, q.TeamHostID, q.Scope, result)
	case "create_project":
		var project domain.Project
		if json.Unmarshal(result, &project) != nil || project.ID == "" {
			return domain.PreconditionFailed
		}
		return requireActiveScope(r, domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID})
	case "apply_worktree":
		attempt, err := r.WorktreeOwner(q.ProjectID, q.TargetID)
		if err != nil {
			return err
		}
		return requireActiveScope(r, domain.Scope{ProjectID: q.ProjectID, ChannelID: attempt.ChannelID})
	case "configure_provider_connection":
		return nil
	case messageRouteOperation:
		return s.remoteMessageScope(r, q.Scope, q.TeamHostID)
	case "set_conversation_pin", "read_direct_chat":
		if q.TargetID == "" {
			return requireActiveScope(r, q.Scope)
		}
		_, err := s.readableDirectChat(r, q.TargetID)
		return err
	case "send_direct_message":
		_, err := s.directChat(r, q.TargetID)
		return err
	case "open_primary_chat":
		id, err := r.PrimaryChatID(q.TargetID)
		if err != nil {
			return err
		}
		var chat domain.DirectChat
		if json.Unmarshal(result, &chat) != nil || id == "" || chat.ID != id || chat.BotID != q.TargetID {
			return domain.PreconditionFailed
		}
		_, err = s.readableDirectChat(r, id)
		return err
	case "create_chat_branch":
		if _, err := s.branchPoint(r, q.Source); err != nil {
			return err
		}
		var chat domain.DirectChat
		if json.Unmarshal(result, &chat) != nil || chat.Branch == nil || chat.Branch.Source != q.Source {
			return domain.PreconditionFailed
		}
		_, err := s.directChat(r, chat.ID)
		return err
	case "mark_inbox_read":
		if len(q.Channels) == 0 {
			return domain.Invalid
		}
		for _, boundary := range q.Channels {
			if err := requireActiveScope(r, boundary.Scope); err != nil {
				return err
			}
			message, err := r.Message(boundary.Scope, boundary.ThroughMessageID)
			if err != nil {
				return err
			}
			if message.SubareaID != boundary.SubareaID {
				return domain.PreconditionFailed
			}
		}
		return nil
	case "answer_decision":
		return s.checkAnswerReceipt(r, q, result)
	default:
		if err := requireActiveScope(r, q.Scope); err != nil {
			return err
		}
		if q.Operation == "cancel_terminal" || q.Operation == "start_terminal" || q.Operation == "reconcile_terminal" {
			var run domain.TerminalRun
			if json.Unmarshal(result, &run) != nil || run.Scope != q.Scope || run.ID == "" || q.TargetID != "" && q.TargetID != run.ID {
				return domain.PreconditionFailed
			}
			_, err := r.Terminal(q.Scope, run.ID)
			return err
		}
		if q.TargetID != "" {
			_, err := r.Task(q.Scope, q.TargetID)
			return err
		}
		return nil
	}
}

func (s *Service) checkAnswerReceipt(r domain.Reader, q domain.ReceiptQuery, result json.RawMessage) error {
	var current, saved domain.Decision
	var err error
	if source := q.Answer.DirectSource; source != nil {
		chat, err := s.directChat(r, source.DirectChatID)
		if err != nil {
			return err
		}
		current, err = r.DirectDecision(q.TargetID)
		if err != nil {
			return err
		}
		if current.DirectChatID != chat.ID || current.BotID != chat.BotID || current.SourceMessageID != source.MessageID {
			return domain.PreconditionFailed
		}
	} else {
		current, err = r.Decision(q.TargetID)
		if err != nil {
			return err
		}
		if err := requireActiveScope(r, current.Scope); err != nil {
			return err
		}
		if source := q.Answer.ChatSource; source != nil && (current.Scope != source.Scope || current.SourceMessageID != source.MessageID || source.SubareaID != "" && current.SubareaID != source.SubareaID) {
			return domain.PreconditionFailed
		}
	}
	if current.Version != q.Answer.Version || current.Status != domain.DecisionAnswered || current.AnswerID == "" ||
		json.Unmarshal(result, &saved) != nil || saved.ID != current.ID || saved.Version != current.Version ||
		saved.AnswerID != current.AnswerID || saved.AnswerMessageID != current.AnswerMessageID {
		return domain.PreconditionFailed
	}
	return nil
}
