package httpapi

import (
	"encoding/json"
	"net/http"

	"agentworkspace/internal/domain"
)

func remoteReceipt[B, R, V any](s domain.Service, method, path string, target func(request, B) domain.ReceiptQuery, project func(R) V) Route {
	return remoteReceiptFor(s, method, path, target, func(_ request, r R) V { return project(r) })
}

func remoteReceiptFor[B, R, V any](s domain.Service, method, path string, target func(request, B) domain.ReceiptQuery, project func(request, R) V) Route {
	return receiptWithInput(s, method, path, target, func(q request, _ B, result R) (V, error) {
		return project(q, result), nil
	})
}

func receiptWithInput[B, R, V any](s domain.Service, method, path string, target func(request, B) domain.ReceiptQuery, project func(request, B, R) (V, error)) Route {
	return receiptRoute(s, method, path, target, remoteInputAllowed, project)
}

func receiptRoute[B, R, V any](s domain.Service, method, path string, target func(request, B) domain.ReceiptQuery, allowed func(request, any) bool, project func(request, B, R) (V, error)) Route {
	const suffix = "/receipt"
	lookup := func(q request, body B, m domain.Mutation) (V, error) {
		var out V
		if m.Key == "" {
			return out, domain.Invalid
		}
		if !allowed(q, body) {
			return out, domain.Forbidden
		}
		raw, err := s.ReadReceipt(q.ctx, target(q, body), m)
		if err != nil {
			return out, resolveProblem(err).Code
		}
		var result R
		if json.Unmarshal(raw, &result) != nil {
			return out, domain.Internal
		}
		return project(q, body, result)
	}
	return Route{http.MethodPost, path + suffix, changeHandler(method, suffix, "", http.StatusOK, lookup)}
}

func receiptTarget[B any](operation, parameter string) func(request, B) domain.ReceiptQuery {
	return func(q request, _ B) domain.ReceiptQuery {
		return domain.ReceiptQuery{Operation: operation, Scope: q.scope, TargetID: q.id(parameter)}
	}
}

func remoteReceiptRoutes(s domain.Service) []Route {
	return []Route{
		remoteReceipt(s, http.MethodPut, "/api/v1/conversations/pin", func(_ request, body domain.ConversationPin) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "set_conversation_pin", Scope: domain.Scope{ProjectID: body.ProjectID, ChannelID: body.ChannelID}, TargetID: body.DirectChatID}
		}, func(pin domain.ConversationPin) domain.ConversationPin { return pin }),
		remoteReceiptFor(s, http.MethodPost, "/api/v1/bots/{bot}/primary-chat", receiptTarget[remotePrimaryInput]("open_primary_chat", "bot"), visibleBotChat),
		remoteReceiptFor(s, http.MethodPost, directChatsPath+"/branches", func(_ request, body remoteBranchInput) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "create_chat_branch", Source: body.Source}
		}, visibleBotChat),
		remoteReceipt(s, http.MethodPost, directChatPath+"/read", receiptTarget[domain.DirectReadInput]("read_direct_chat", "chat"), visibleChat),
		remoteReceipt(s, http.MethodPost, directChatPath+"/messages", receiptTarget[domain.DirectMessageInput]("send_direct_message", "chat"), visibleResult),
		remoteReceiptFor(s, http.MethodPost, messagesPath, func(q request, body remoteChannelMessage) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "send_message", Scope: q.scope, TeamHostID: body.TeamHostID}
		}, visibleChannelResult),
		remoteReceipt(s, http.MethodPost, channelPath+"/tasks", receiptTarget[domain.TaskInput]("create_task", ""), visibleTask),
		remoteReceipt(s, http.MethodPost, taskPath+"/attempts", receiptTarget[domain.AttemptInput]("start_attempt", "task"), visibleAttempt),
		remoteReceipt(s, http.MethodPost, taskPath+"/pause", receiptTarget[struct{}]("pause_task", "task"), visibleTask),
		remoteReceipt(s, http.MethodPost, taskPath+"/resume", receiptTarget[struct{}]("resume_task", "task"), visibleTask),
		remoteReceipt(s, http.MethodPost, taskPath+"/cancel", receiptTarget[cancelTaskInput]("cancel_task", "task"), visibleTask),
		remoteReceipt(s, http.MethodPost, "/api/v1/me/inbox/read", func(_ request, body domain.InboxReadInput) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "mark_inbox_read", Channels: body.Channels}
		}, func(n int) int { return n }),
		remoteReceipt(s, http.MethodPost, "/api/v1/me/decisions/{decision}/answer", func(q request, body decisionAnswerRequest) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "answer_decision", TargetID: q.id("decision"), Answer: body.AnswerInput}
		}, visibleDecision),
	}
}
