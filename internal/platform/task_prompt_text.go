package platform

import (
	"errors"
	"strings"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type taskPromptText struct {
	Title              string      `json:"title,omitempty"`
	Description        string      `json:"description,omitempty"`
	Acceptance         string      `json:"acceptance,omitempty"`
	DescriptionSources []domain.ID `json:"description_sources,omitempty"`
	AcceptanceSourceID domain.ID   `json:"acceptance_source_id,omitempty"`
	acceptanceSequence int64
	includeDescription bool
	parentTaskID       domain.ID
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
		return taskPromptText{Title: task.Title, Description: task.Description, Acceptance: task.Acceptance}, nil
	}
	request, err := taskPromptSource(r, scope, origin.MessageID)
	if err != nil || request.ID == "" {
		return out, err
	}
	switch {
	case origin.Preparation && request.SourceKind == domain.SourceMember:
		return taskPromptText{Title: task.Title, Description: origin.PreparationDescription, Acceptance: task.Acceptance,
			parentTaskID: origin.ParentTaskID}, nil
	case origin.AuthorityKind == domain.RepairAuthority && request.SourceKind == domain.SourcePolicy && request.SenderID == domain.LocalUser:
		return repairTaskPromptText(r, scope, task, origin.MandateID, request)
	case request.SourceKind == domain.SourceUser && request.SenderID == domain.LocalUser:
		return chatTaskPromptText(r, scope, request, origin.TaskTextSources)
	case origin.AuthorityKind == domain.PolicyAuthority && request.SourceKind == domain.SourceMember:
		return taskPromptText{Title: task.Title, Description: request.Content, Acceptance: task.Acceptance, DescriptionSources: []domain.ID{request.ID}, includeDescription: true}, nil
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
	if sources.AcceptanceQuote != "" {
		if sources.AcceptanceMessageID == "" {
			return out, nil
		}
		acceptance, revision, err := currentRouteCriterion(r, request, routeproposal.AcceptanceCriterion{
			MessageID: sources.AcceptanceMessageID, Quote: sources.AcceptanceQuote,
		})
		if errors.Is(err, domain.PreconditionFailed) || (err == nil && revision != sources.AcceptanceRevision) {
			return out, nil
		}
		if err == nil {
			out.Acceptance, out.AcceptanceSourceID, out.acceptanceSequence = sources.AcceptanceQuote, acceptance.ID, acceptance.Sequence
		}
		return out, err
	}
	acceptance, err := taskPromptSource(r, scope, sources.AcceptanceMessageID)
	if acceptance.SourceKind == domain.SourceUser && acceptance.SenderID == domain.LocalUser && strings.TrimSpace(acceptance.Content) != "" {
		out.Acceptance, out.AcceptanceSourceID, out.acceptanceSequence = acceptance.Content, acceptance.ID, acceptance.Sequence
	}
	return out, err
}

func repairTaskPromptText(r domain.Reader, scope domain.Scope, task domain.TaskDetails, mandateID domain.ID, request domain.Message) (taskPromptText, error) {
	out := taskPromptText{Title: "修复任务", Description: request.Content, DescriptionSources: []domain.ID{request.ID}}
	for _, link := range task.Lineage {
		if link.Kind != "repair" || link.Scope != scope || link.ChildTaskID != task.ID || link.ChildMandateID != mandateID {
			continue
		}
		parent, err := r.Task(scope, link.ParentTaskID)
		if err != nil {
			return out, err
		}
		text, err := loadTaskPromptText(r, scope, parent)
		if text.Title != "" {
			out.Title = "修复：" + text.Title
		}
		if text.Description != "" {
			out.Description = text.Description + "\n" + out.Description
			out.DescriptionSources = append(text.DescriptionSources, request.ID)
		}
		out.Acceptance, out.AcceptanceSourceID, out.acceptanceSequence = text.Acceptance, text.AcceptanceSourceID, text.acceptanceSequence
		return out, err
	}
	return out, nil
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
