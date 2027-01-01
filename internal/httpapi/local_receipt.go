package httpapi

import (
	"net/http"

	"agentworkspace/internal/domain"
)

func localReceipt[B, R, V any](s domain.Service, path string, target func(request, B) domain.ReceiptQuery, project func(R) V) Route {
	return localAccountRoute(receiptRoute(s, http.MethodPost, path, target,
		func(q request, _ any) bool { return localUserRequest(q.r) },
		func(_ request, _ B, r R) (V, error) { return project(r), nil }))
}

func localReceiptRoutes(s domain.Service) []Route {
	task := func(t domain.Task) domain.Task {
		t.Preview = nil
		t.Description, t.Requirement = "", ""
		return t
	}
	return []Route{
		localReceipt(s, "/api/v1/projects", receiptTarget[domain.ProjectInput]("create_project", ""), func(p domain.Project) domain.Project {
			p.Description, p.RootPath = "", ""
			return p
		}),
		localReceipt(s, messagesPath, receiptTarget[domain.MessageInput]("send_message", ""), visibleResult),
		localReceipt(s, directChatPath+"/messages", receiptTarget[domain.DirectMessageInput]("send_direct_message", "chat"), visibleResult),
		localReceipt(s, "/api/v1/me/decisions/{decision}/answer", func(q request, in decisionAnswerRequest) domain.ReceiptQuery {
			return domain.ReceiptQuery{Operation: "answer_decision", TargetID: q.id("decision"), Answer: in.AnswerInput}
		}, visibleDecision),
		localReceipt(s, channelPath+"/tasks", receiptTarget[domain.TaskInput]("create_task", ""), task),
		localReceipt(s, channelPath+"/subareas", receiptTarget[domain.SubareaInput]("create_subarea", ""), task),
		localReceipt(s, attemptPath+"/apply-worktree", receiptTarget[domain.WorktreeApplyInput]("apply_worktree", "attempt"),
			func(r domain.WorktreeApplyResult) domain.WorktreeApplyResult { return r }),
		localReceipt(s, "/api/v1/providers/{provider}/configuration", receiptTarget[domain.ConnectionModel]("configure_provider_connection", "provider"),
			func(model domain.ConnectionModel) domain.ConnectionModel { return model }),
	}
}
