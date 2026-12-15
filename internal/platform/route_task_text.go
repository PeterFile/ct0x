package platform

import (
	"errors"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

var taskTextStale = domain.Problem{Code: domain.PreconditionFailed, Message: "任务原文在当前频道不可用，请重新确认"}

func localRouteTextInScope(scope domain.Scope, m domain.Message) bool {
	return scope.ChannelID != "" && m.ID != "" && m.Scope == scope && m.SourceKind == domain.SourceUser && m.SenderID == domain.LocalUser
}

func currentTaskTextSource(r domain.Reader, request domain.Message, id domain.ID) (domain.Message, int64, error) {
	message, err := r.Message(request.Scope, id)
	if errors.Is(err, domain.NotFound) {
		return domain.Message{}, 0, taskTextStale
	}
	if err != nil {
		return domain.Message{}, 0, err
	}
	if !localRouteTextInScope(request.Scope, message) || message.Sequence > request.Sequence ||
		(message.Sequence == request.Sequence && message.ID != request.ID) {
		return domain.Message{}, 0, taskTextStale
	}
	return message, message.Sequence, nil
}

func currentRouteRequirement(r domain.Reader, request domain.Message, requirement routeproposal.SupplementalRequirement) (domain.Message, int64, error) {
	id := requirement.MessageID
	if id == "" {
		id = request.ID
	}
	message, revision, err := currentTaskTextSource(r, request, id)
	if err == nil && !routeproposal.RequirementMatchesSource(requirement.Quote, message.Content) {
		err = taskTextStale
	}
	return message, revision, err
}

func checkApprovedTaskText(r domain.Reader, request domain.Message, input domain.TaskInput) error {
	sources, err := r.TaskTextSources(request.Scope, request.ID)
	if errors.Is(err, domain.NotFound) {
		return nil
	}
	if err != nil || sources.GoalSummary == "" {
		return err
	}
	proposal, ok, err := taskRouteSource(r, request)
	if err != nil {
		return err
	}
	if !ok || proposal.GoalSummary != sources.GoalSummary {
		return taskTextStale
	}
	if sources.PriorRequestID != "" {
		if _, err := priorRequest(r, request, sources.PriorRequestID); err != nil {
			return err
		}
	}
	if sources.ObjectiveMessageID != "" {
		_, revision, err := currentTaskTextSource(r, request, sources.ObjectiveMessageID)
		if err != nil {
			return err
		}
		if revision != sources.ObjectiveRevision {
			return taskTextStale
		}
	}
	if input.Requirement != sources.RequirementQuote {
		return taskTextStale
	}
	if sources.RequirementMessageID != "" || sources.RequirementQuote != "" {
		if sources.RequirementMessageID == "" || sources.RequirementQuote == "" {
			return taskTextStale
		}
		_, revision, err := currentRouteRequirement(r, request, routeproposal.SupplementalRequirement{
			MessageID: sources.RequirementMessageID, Quote: sources.RequirementQuote,
		})
		if err != nil {
			return err
		}
		if revision != sources.RequirementRevision {
			return taskTextStale
		}
	}
	return nil
}
