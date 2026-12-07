package platform

import (
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

func proposeExperienceConfirmation(tx domain.Transaction, events *[]domain.Event, a access, task domain.TaskDetails,
	in domain.ExperienceInput) (domain.Decision, error) {
	scope := a.turn.Scope
	original, err := validateExperienceCandidate(tx, scope, in)
	if err != nil {
		return domain.Decision{}, err
	}
	revision, err := tx.MessageRouteCorrectionRevision(scope, original.ID)
	if err != nil {
		return domain.Decision{}, err
	}
	p, err := policy(tx, scope)
	if err != nil {
		return domain.Decision{}, err
	}
	var lines []string
	if task.ID != "" {
		lines = append(lines, "关联任务 "+task.Title)
	}
	if in.Artifact != nil {
		artifact, err := tx.Artifact(scope, in.Artifact.ArtifactID)
		if err != nil {
			return domain.Decision{}, err
		}
		version, err := tx.ArtifactVersion(scope, *in.Artifact)
		if err != nil {
			return domain.Decision{}, err
		}
		lines = append(lines, "成果 "+artifact.Name+" · "+version.CreatedAt.Format("2006-01-02 15:04:05.999999999 MST"))
	}
	source := []domain.Message{original}
	if _, err := sanitizePreparationMessages(tx, scope, source); err != nil {
		return domain.Decision{}, err
	}
	excerpt := []rune(source[0].Content)
	lines = append(lines, "原消息 "+string(excerpt[:min(len(excerpt), 240)]))
	d := domain.Decision{ID: newID(), Scope: scope, SourceMessageID: original.ID, AuthorMemberID: domain.Platform,
		OwnerMemberID: a.member.ID, Kind: domain.GeneralDecision, Relay: "origin_thread", Status: domain.DecisionOpen,
		Version: 1, CreatedAt: now(), Question: domain.DecisionQuestion{Text: "收录这条项目经验？", Facts: strings.Join(lines, "\n"),
			Action: domain.ConfirmExperience, PolicyRevision: p.Revision,
			Options:    []domain.DecisionOption{{Label: "采用该结论", Effect: string(domain.ConfirmExperience)}, {Label: "继续讨论", Effect: "dismiss"}},
			Experience: &domain.ExperienceConfirmation{Candidate: in, SourceCorrection: revision, PolicyID: p.ID, TaskRevision: task.Revision}}}
	if a.task.ID != "" {
		d.TaskID, d.TaskRevision = a.task.ID, a.task.Revision
		d.AssignmentID, d.MandateID, d.AuthorityGeneration = a.task.Assignment.ID, a.task.Mandate.ID, a.task.Mandate.AuthorityGeneration
	}
	current, err := tx.MatchingPendingDecision(d)
	if !errors.Is(err, domain.NotFound) {
		return current, err
	}
	emit(events, domain.EventDecision, scope, d.ID)
	return d, tx.SaveDecision(d)
}

func answerExperienceConfirmation(tx domain.Transaction, events *[]domain.Event, d domain.Decision, p domain.Policy, activeTask domain.TaskDetails,
	option domain.DecisionOption, answer domain.AnswerInput, message domain.Message) error {
	if answer.OptionIndex == nil || answer.Text != "" || answer.MemberID != "" || answer.Permanent || answer.Review != nil {
		return domain.Invalid
	}
	switch option.Effect {
	case "dismiss":
		return nil
	case string(domain.ConfirmExperience):
	default:
		return domain.Invalid
	}
	proof := d.Question.Experience
	if proof == nil || d.AuthorMemberID != domain.Platform || d.SourceMessageID != proof.Candidate.OriginalMessageID ||
		p.ID != proof.PolicyID || *answer.OptionIndex != 0 {
		return domain.PreconditionFailed
	}
	candidate := proof.Candidate
	original, err := validateExperienceCandidate(tx, d.Scope, candidate)
	if err != nil {
		return err
	}
	revision, err := tx.MessageRouteCorrectionRevision(d.Scope, original.ID)
	if err != nil {
		return err
	}
	if revision != proof.SourceCorrection {
		return domain.PreconditionFailed
	}
	if candidate.TaskID != "" {
		task, err := tx.Task(d.Scope, candidate.TaskID)
		if err != nil {
			return err
		}
		if task.Revision != proof.TaskRevision {
			return domain.PreconditionFailed
		}
	}
	member, err := tx.Member(d.Scope, d.OwnerMemberID)
	if err != nil {
		return err
	}
	if !memberAllowsTool(member, domain.ToolRecordExperience) {
		return domain.Forbidden
	}
	if err := validateExperienceArtifact(tx, d.Scope, member.ID, activeTask, candidate.Artifact); err != nil {
		return err
	}
	candidate.ConfirmationMessageID = message.ID
	_, err = insertExperience(tx, events, d.Scope, d.ID, candidate, message.CreatedAt, message.CreatedAt)
	return err
}
