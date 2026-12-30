package httpapi

import (
	"net/http"
	"slices"
	"strings"

	"agentworkspace/internal/coordination/publication"
	"agentworkspace/internal/domain"
)

type remoteMessageResult struct {
	TeamHostID       domain.ExecutionNodeID            `json:"team_host_id,omitempty"`
	Message          remoteMessage                     `json:"message"`
	Deliveries       []domain.Delivery                 `json:"deliveries"`
	DeliveryOutcomes []domain.RecipientDeliveryOutcome `json:"delivery_outcomes,omitempty"`
}

func visibleResult(r domain.MessageResult) remoteMessageResult {
	deliveries := slices.Clone(r.Deliveries)
	for i := range deliveries {
		deliveries[i].Error = ""
	}
	return remoteMessageResult{Message: visibleMessage(r.Message), Deliveries: deliveries, DeliveryOutcomes: visibleOutcomes(r.DeliveryOutcomes)}
}

type remoteAttempt struct {
	domain.Scope
	ID     domain.ID       `json:"id"`
	TaskID domain.ID       `json:"task_id"`
	State  domain.RunState `json:"state"`
}

func visibleAttempt(a domain.Attempt) remoteAttempt {
	return remoteAttempt{Scope: domain.Scope{ProjectID: a.ProjectID, ChannelID: a.ChannelID}, ID: a.ID, TaskID: a.TaskID, State: a.State}
}

func requestsPublication(text string) bool {
	return publication.Input(domain.WorkInput{Content: text}).Requested()
}

func remoteMessageAllowed(content string, ids []domain.ID) bool {
	for i := len(ids) - 1; i >= 0; i-- {
		file := content
		content = ""
		if last := strings.LastIndex(file, "\n\n"); last >= 0 {
			content, file = file[:last], file[last+2:]
		}
		if !strings.HasPrefix(file, "[") || !strings.HasSuffix(file, "/attachments/"+string(ids[i])+"/content)") || strings.ContainsAny(file, "\r\n") {
			return false
		}
	}
	return !requestsPublication(content)
}

type remotePrimaryInput struct {
	TeamHostID domain.ExecutionNodeID `json:"team_host_id,omitempty"`
}

type remoteBranchInput struct {
	domain.BranchInput
	TeamHostID domain.ExecutionNodeID `json:"team_host_id,omitempty"`
}

func remoteInputAllowed(q request, body any) bool {
	switch in := body.(type) {
	case remotePrimaryInput:
		return in.TeamHostID == remoteTeamHost(q.ctx)
	case domain.ConversationPin, domain.TerminalStart, struct{}, domain.DirectReadInput, domain.InboxReadInput, cancelTaskInput:
		return true
	case remoteBranchInput:
		return in.TeamHostID == remoteTeamHost(q.ctx) && in.Model == nil && in.Worktree == nil
	case domain.DirectMessageInput:
		return remoteMessageAllowed(in.Content, in.AttachmentIDs)
	case domain.TeamGroupInput:
		host := remoteTeamHost(q.ctx)
		if host == "" || len(in.Bots) < domain.MinBotGroupMembers || len(in.Bots) > domain.MaxBotGroupMembers {
			return false
		}
		for _, ref := range in.Bots {
			if ref.TeamHostID != host {
				return false
			}
		}
		return true
	case domain.TeamBotRef:
		return in.TeamHostID != "" && in.TeamHostID == remoteTeamHost(q.ctx)
	case remoteChannelMessage:
		return (in.TeamHostID == "" || in.TeamHostID == remoteTeamHost(q.ctx)) && remoteInputAllowed(q, in.MessageInput)
	case domain.MessageInput:
		return len(in.References) == 0 && in.SteerTurnID == "" && in.QueueTurnID == "" &&
			!publication.Message(q.scope, in).Requested() && remoteMessageAllowed(in.Content, in.AttachmentIDs)
	case domain.TaskInput:
		return in.RepositoryIDs == nil && (in.Kind == "" || in.Kind == domain.GeneralTask) &&
			!publication.Task(in).Requested() && !requestsPublication(in.Title) && !requestsPublication(in.Description) && !requestsPublication(in.Requirement)
	case domain.AttemptInput:
		return in.SwitchID == "" && in.ActiveAttemptID == ""
	case decisionAnswerRequest:
		if in.Permanent || requestsPublication(in.Text) {
			return false
		}
		for _, answer := range in.Answers {
			if requestsPublication(answer.Text) {
				return false
			}
		}
		return true
	}
	return false
}

func remoteChange[B, R any](method, pattern string, status int, call func(request, B, domain.Mutation) (R, error)) Route {
	return change(method, pattern, "", status, func(q request, body B, m domain.Mutation) (R, error) {
		if m.Key == "" {
			var zero R
			return zero, domain.Invalid
		}
		if !remoteInputAllowed(q, body) {
			var zero R
			return zero, domain.Forbidden
		}
		result, err := call(q, body, m)
		if err != nil {
			return result, resolveProblem(err).Code
		}
		return result, nil
	})
}

func remoteWrites(s domain.Service) []Route {
	return []Route{
		attachmentUploadRoute(s, channelPath),
		attachmentUploadRoute(s, directChatPath),
		remoteChange(http.MethodPut, "/api/v1/conversations/pin", http.StatusOK, func(q request, in domain.ConversationPin, m domain.Mutation) (domain.ConversationPin, error) {
			return s.SetConversationPin(q.ctx, in, m)
		}),
		remoteChange(http.MethodPost, "/api/v1/bots/{bot}/primary-chat", http.StatusOK, func(q request, _ remotePrimaryInput, m domain.Mutation) (remoteChat, error) {
			chat, err := s.OpenPrimaryChat(q.ctx, q.id("bot"), m)
			return visibleBotChat(q, chat), err
		}),
		remoteChange(http.MethodPost, directChatsPath+"/branches", http.StatusCreated, func(q request, in remoteBranchInput, m domain.Mutation) (remoteChat, error) {
			chat, err := s.CreateBranch(q.ctx, in.BranchInput, m)
			return visibleBotChat(q, chat), err
		}),
		remoteChange(http.MethodPost, directChatPath+"/read", http.StatusOK, func(q request, in domain.DirectReadInput, m domain.Mutation) (remoteChat, error) {
			chat, err := s.ReadDirectChat(q.ctx, q.id("chat"), in, m)
			return visibleChat(chat), err
		}),
		remoteChange(http.MethodPost, directChatPath+"/messages", http.StatusCreated, func(q request, in domain.DirectMessageInput, m domain.Mutation) (remoteMessageResult, error) {
			result, err := s.SendDirectMessage(q.ctx, q.id("chat"), in, m)
			return visibleResult(result), err
		}),
		remoteChange(http.MethodPost, messagesPath, http.StatusCreated, func(q request, in remoteChannelMessage, m domain.Mutation) (remoteMessageResult, error) {
			in.MessageInput.TeamHostID = in.TeamHostID
			result, err := s.SendMessage(q.ctx, q.scope, in.MessageInput, m)
			return visibleChannelResult(q, result), err
		}),
		remoteChange(http.MethodPost, channelPath+"/tasks", http.StatusCreated, func(q request, in domain.TaskInput, m domain.Mutation) (domain.Task, error) {
			task, err := s.CreateTask(q.ctx, q.scope, in, m)
			return visibleTask(task), err
		}),
		remoteChange(http.MethodPost, taskPath+"/attempts", http.StatusCreated, func(q request, in domain.AttemptInput, m domain.Mutation) (remoteAttempt, error) {
			a, err := s.StartAttempt(q.ctx, q.scope, q.id("task"), in, m)
			return visibleAttempt(a), err
		}),
		remoteChange(http.MethodPost, taskPath+"/pause", http.StatusOK, func(q request, _ struct{}, m domain.Mutation) (domain.Task, error) {
			task, err := s.SetTaskPause(q.ctx, q.scope, q.id("task"), true, m)
			return visibleTask(task), err
		}),
		remoteChange(http.MethodPost, taskPath+"/resume", http.StatusOK, func(q request, _ struct{}, m domain.Mutation) (domain.Task, error) {
			task, err := s.SetTaskPause(q.ctx, q.scope, q.id("task"), false, m)
			return visibleTask(task), err
		}),
		remoteChange(http.MethodPost, taskPath+"/cancel", http.StatusAccepted, func(q request, in cancelTaskInput, m domain.Mutation) (domain.Task, error) {
			task, err := s.CancelTask(q.ctx, q.scope, q.id("task"), in.Reason, m)
			return visibleTask(task), err
		}),
		remoteChange(http.MethodPost, "/api/v1/me/inbox/read", http.StatusOK, func(q request, in domain.InboxReadInput, m domain.Mutation) (int, error) {
			return s.MarkInboxRead(q.ctx, in, m)
		}),
		remoteChange(http.MethodPost, "/api/v1/me/decisions/{decision}/answer", http.StatusOK, func(q request, in decisionAnswerRequest, m domain.Mutation) (domain.Decision, error) {
			d, err := s.AnswerDecision(q.ctx, q.id("decision"), in.AnswerInput, m)
			return visibleDecision(d), err
		}),
	}
}
