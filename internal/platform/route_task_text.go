package platform

import (
	"errors"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

var taskTextStale = domain.Problem{Code: domain.PreconditionFailed, Message: "任务原文已不属于当前话题或版本，请重新确认"}

func localRouteTextInScope(scope domain.Scope, m domain.Message) bool {
	return scope.ThreadID != "" && m.ID != "" && m.ProjectID == scope.ProjectID && m.ChannelID == scope.ChannelID &&
		m.EffectiveThreadID == scope.ThreadID && m.SourceKind == domain.SourceUser && m.SenderID == domain.LocalUser
}

func (snap routeSnapshot) matchesTaskText(p routeproposal.Proposal, current string) bool {
	candidate := func(id domain.ID) string {
		thread := snap.ExplicitThread
		if thread == "" {
			thread = snap.Quote.EffectiveThreadID
		}
		if thread == "" {
			switch p.Topic.Kind {
			case routeproposal.Timeline:
				thread = snap.TextThread
			case routeproposal.ExistingTopic:
				thread = p.Topic.ThreadID
			}
		}
		if thread == "" || thread != snap.TextThread {
			return ""
		}
		for _, source := range snap.TextSources {
			if source.ID == id {
				return source.Text
			}
		}
		return ""
	}
	if !utf8.ValidString(p.GoalSummary) || (p.ObjectiveMessageID != "" &&
		(p.Intent != routeproposal.BeginWork || candidate(p.ObjectiveMessageID) == "")) {
		return false
	}
	criterion := p.Acceptance
	if criterion == nil {
		return true
	}
	if !routeproposal.CanProposeCriterion(p.Intent) {
		return false
	}
	if criterion.MessageID != "" {
		current = candidate(criterion.MessageID)
	}
	return routeproposal.CriterionMatchesSource(criterion.Quote, current)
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
	revision, err := r.MessageRouteCorrectionRevision(request.Scope, message.ID)
	return message, revision, err
}

func currentRouteCriterion(r domain.Reader, request domain.Message, criterion routeproposal.AcceptanceCriterion) (domain.Message, int64, error) {
	id := criterion.MessageID
	if id == "" {
		id = request.ID
	}
	message, revision, err := currentTaskTextSource(r, request, id)
	if err == nil && !routeproposal.CriterionMatchesSource(criterion.Quote, message.Content) {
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
	proposal, ok, err := messageRouteProposal(r, request)
	if err != nil {
		return err
	}
	if !ok || proposal.GoalSummary != sources.GoalSummary {
		return taskTextStale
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
	if sources.AcceptanceMessageID != "" || sources.AcceptanceQuote != "" {
		if sources.AcceptanceMessageID == "" || sources.AcceptanceQuote == "" {
			return taskTextStale
		}
		_, revision, err := currentRouteCriterion(r, request, routeproposal.AcceptanceCriterion{
			MessageID: sources.AcceptanceMessageID, Quote: sources.AcceptanceQuote,
		})
		if err != nil {
			return err
		}
		if revision != sources.AcceptanceRevision || input.Acceptance != sources.AcceptanceQuote {
			return taskTextStale
		}
	}
	return nil
}
