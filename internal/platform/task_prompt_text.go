package platform

import (
	"errors"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type taskPromptText struct {
	Title               string      `json:"title,omitempty"`
	Description         string      `json:"description,omitempty"`
	Requirement         string      `json:"requirement,omitempty"`
	DescriptionSources  []domain.ID `json:"description_sources,omitempty"`
	RequirementSourceID domain.ID   `json:"requirement_source_id,omitempty"`
	requirementSequence int64
	includeDescription  bool
	parentTaskID        domain.ID
}

func loadTaskPromptText(r domain.Reader, scope domain.Scope, task domain.TaskDetails) (out taskPromptText, err error) {
	if scope.ProjectID != task.ProjectID || scope.ChannelID != task.ChannelID {
		return out, nil
	}
	origin, err := r.TaskTextOrigin(scope, task.ID)
	if errors.Is(err, domain.NotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if origin.ApprovedDraft || (origin.AuthorityKind == domain.ExplicitAuthority && origin.MessageID == "") {
		return taskPromptText{Title: task.Title, Description: task.Description, Requirement: task.Requirement}, nil
	}
	request, err := taskPromptSource(r, scope, origin.MessageID)
	if err != nil || request.ID == "" {
		return out, err
	}
	switch {
	case origin.Preparation && request.SourceKind == domain.SourceMember:
		return taskPromptText{Title: task.Title, Description: origin.PreparationDescription, Requirement: task.Requirement,
			parentTaskID: origin.ParentTaskID}, nil
	case request.SourceKind == domain.SourceUser && request.SenderID == domain.LocalUser:
		return chatTaskPromptText(r, scope, request, origin.TaskTextSources)
	case origin.AuthorityKind == domain.PolicyAuthority && request.SourceKind == domain.SourceMember:
		return taskPromptText{Title: task.Title, Description: request.Content, Requirement: task.Requirement, DescriptionSources: []domain.ID{request.ID}, includeDescription: true}, nil
	}
	return out, nil
}

func chatTaskPromptText(r domain.Reader, scope domain.Scope, request domain.Message, sources domain.TaskTextSources) (taskPromptText, error) {
	out := taskPromptText{Title: taskRouteTitle(request.Content), Description: request.Content,
		DescriptionSources: []domain.ID{request.ID}}
	goal, err := taskPromptSource(r, scope, sources.ObjectiveMessageID)
	if err == nil && goal.ID != "" && sources.GoalSummary != "" {
		var revision int64
		goal, revision, err = currentTaskTextSource(r, request, goal.ID)
		if errors.Is(err, domain.PreconditionFailed) || (err == nil && revision != sources.ObjectiveRevision) {
			goal, err = domain.Message{}, nil
		}
	}
	if err != nil {
		return out, err
	}
	if (goal.SourceKind == domain.SourceUser && goal.SenderID == domain.LocalUser) ||
		(goal.SourceKind == domain.SourceMember && goal.ID == request.ReplyToMessageID) {
		out.Title = taskRouteTitle(goal.Content)
		out.Description += "\n" + goal.Content
		out.DescriptionSources = append(out.DescriptionSources, goal.ID)
	}
	if sources.RequirementQuote == "" || sources.RequirementMessageID == "" {
		return out, nil
	}
	original, revision, err := currentRouteRequirement(r, request, routeproposal.SupplementalRequirement{
		MessageID: sources.RequirementMessageID, Quote: sources.RequirementQuote,
	})
	if errors.Is(err, domain.PreconditionFailed) || (err == nil && revision != sources.RequirementRevision) {
		return out, nil
	}
	if err == nil {
		out.Requirement, out.RequirementSourceID, out.requirementSequence = sources.RequirementQuote, original.ID, original.Sequence
	}
	return out, err
}

func taskPromptSource(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	if id == "" {
		return domain.Message{}, nil
	}
	source, err := r.Message(scope, id)
	if errors.Is(err, domain.NotFound) {
		return domain.Message{}, nil
	}
	return source, err
}
