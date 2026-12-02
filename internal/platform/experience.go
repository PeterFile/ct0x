package platform

import (
	"context"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

const experienceWakePrefix = "experience:"

func (s *Service) SaveExperience(ctx context.Context, project domain.ID, in domain.ExperienceInput, m domain.Mutation) (domain.ProjectExperience, error) {
	scope := domain.Scope{ProjectID: project, ChannelID: in.ChannelID, ThreadID: in.ThreadID}
	return mutate(ctx, s, "save_experience", domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectExperience, error) {
		return saveExperience(tx, events, scope, in)
	})
}

func saveExperience(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, in domain.ExperienceInput) (domain.ProjectExperience, error) {
	var out domain.ProjectExperience
	original, err := tx.Message(scope, in.OriginalMessageID)
	if err != nil {
		return out, err
	}
	if scope.ThreadID == "" || in.Component == "" || in.Problem == "" || in.Decision == "" {
		return out, domain.Invalid
	}
	confirmed, err := experienceEvidence(tx, scope, in.ConfirmationMessageID, in.ReviewID, in.SubmissionID, in.TaskID, in.Artifact)
	if err != nil {
		return out, err
	}
	if confirmed < original.Sequence && confirmed != 0 {
		return out, domain.PreconditionFailed
	}
	at := now()
	out = domain.ProjectExperience{ID: newID(), ProjectID: scope.ProjectID, ExperienceInput: in, ConfirmedAt: at, SelectedAt: at}
	emit(events, domain.EventExperience, scope, out.ID)
	return out, tx.SaveExperience(out)
}

func recordMemberExperience(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolRecordExperienceInput) (domain.ProjectExperience, error) {
	var out domain.ProjectExperience
	scope := a.turn.Scope
	if a.delegation != nil || (a.task.ID != "" && in.TaskID != "" && in.TaskID != a.task.ID) {
		return out, domain.Forbidden
	}
	taskID := in.TaskID
	if a.task.ID != "" {
		taskID = a.task.ID
	}
	if taskID != "" && taskID != a.task.ID {
		if _, err := tx.Task(scope, taskID); err != nil {
			return out, err
		}
	}
	if in.Artifact != nil {
		version, err := tx.ArtifactVersion(scope, *in.Artifact)
		if err != nil {
			return out, err
		}
		if version.AuthorID != a.member.ID && !taskArtifact(a.task, version) {
			refs, err := tx.ArtifactReadReferences(scope, a.member.ID, []domain.ArtifactRef{*in.Artifact})
			if err != nil {
				return out, err
			}
			if len(refs) == 0 {
				return out, domain.Forbidden
			}
		}
	}
	return saveExperience(tx, events, scope, domain.ExperienceInput{
		ChannelID: scope.ChannelID, ThreadID: scope.ThreadID, Problem: in.Problem, Decision: in.Decision,
		Component: in.Component, ApplicableVersion: in.ApplicableVersion, Conditions: in.Conditions,
		OriginalMessageID: in.OriginalMessageID, ConfirmationMessageID: in.ConfirmationMessageID,
		ReviewID: in.ReviewID, SubmissionID: in.SubmissionID, TaskID: taskID, Artifact: in.Artifact,
	})
}

func (s *Service) RetireExperience(ctx context.Context, project, id domain.ID, in domain.RetireExperienceInput, m domain.Mutation) (domain.ProjectExperience, error) {
	return mutate(ctx, s, "retire_experience:"+string(id), domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectExperience, error) {
		out, err := tx.Experience(project, id)
		if err != nil {
			return out, err
		}
		if out.RetiredAt != nil {
			return out, domain.Conflict
		}
		scope := domain.Scope{ProjectID: project, ChannelID: out.ChannelID, ThreadID: out.ThreadID}
		if in.RetirementMessageID == "" {
			return out, domain.Invalid
		}
		seq, err := experienceEvidence(tx, scope, in.RetirementMessageID, in.ReviewID, in.SubmissionID, in.TaskID, in.Artifact)
		if err != nil {
			return out, err
		}
		if out.ConfirmationMessageID != "" {
			confirmation, err := tx.Message(scope, out.ConfirmationMessageID)
			if err != nil {
				return out, err
			}
			if seq <= confirmation.Sequence {
				return out, domain.PreconditionFailed
			}
		}
		at := now()
		out.RetiredAt, out.Retirement = &at, &in
		emit(events, domain.EventExperience, scope, id)
		return out, tx.SaveExperience(out)
	})
}

func (s *Service) ShareExperience(ctx context.Context, project, id domain.ID, in domain.ShareExperienceInput, m domain.Mutation) (domain.MessageResult, error) {
	return mutate(ctx, s, "share_experience:"+string(id), domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.MessageResult, error) {
		var out domain.MessageResult
		item, err := tx.Experience(project, id)
		if err != nil {
			return out, err
		}
		if in.ThreadID == "" || in.RecipientMemberID == "" || in.ThreadID == item.ThreadID {
			return out, domain.Invalid
		}
		scope := domain.Scope{ProjectID: project, ChannelID: item.ChannelID, ThreadID: in.ThreadID}
		if _, err := tx.Thread(scope, scope.ThreadID); err != nil {
			return out, err
		}
		member, err := tx.Member(scope, in.RecipientMemberID)
		if err != nil {
			return out, err
		}
		if member.Status != domain.MemberActive || member.TaskID != "" {
			return out, domain.Forbidden
		}
		out.Message, err = recordMessage(tx, events, scope, domain.LocalUser, domain.SourcePolicy, "请查看本次分享的项目经验，核对适用范围和出处。")
		if err != nil {
			return out, err
		}
		delivery, err := enqueue(tx, events, out.Message, member.ID, domain.Wakeup{Reason: experienceWakePrefix + string(item.ID)})
		out.Deliveries = []domain.Delivery{delivery}
		return out, err
	})
}

func sharedExperience(r domain.Reader, w domain.Wakeup) (domain.ProjectExperience, error) {
	id, shared := strings.CutPrefix(w.Reason, experienceWakePrefix)
	if !shared {
		return domain.ProjectExperience{}, nil
	}
	item, err := r.Experience(w.ProjectID, domain.ID(id))
	if err != nil {
		return item, err
	}
	if item.ChannelID != w.ChannelID {
		return domain.ProjectExperience{}, domain.Forbidden
	}
	return item, nil
}

func requireHumanExperienceMessage(r domain.Reader, scope domain.Scope, m domain.Message) error {
	if m.SenderID != domain.LocalUser {
		return domain.Forbidden
	}
	if m.SourceKind == domain.SourceUser {
		return nil
	}
	if m.SourceKind != domain.SourcePolicy || m.ReplyToMessageID == "" {
		return domain.Forbidden
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.DecisionReceipts(scope, q)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(page.Items, func(d domain.Decision) bool {
			return d.AnswerMessageID == m.ID && d.SourceMessageID == m.ReplyToMessageID && d.AnswerText == m.Content
		}) {
			return nil
		}
		if page.NextCursor == "" {
			return domain.Forbidden
		}
		q.Before = page.NextCursor
	}
}

func experienceEvidence(r domain.Reader, scope domain.Scope, message, review, submission, task domain.ID, artifact *domain.ArtifactRef) (int64, error) {
	var sequence int64
	if message != "" {
		m, err := r.Message(scope, message)
		if err != nil {
			return 0, err
		}
		if err := requireHumanExperienceMessage(r, scope, m); err != nil {
			return 0, err
		}
		sequence = m.Sequence
	}
	if review != "" || submission != "" {
		if review == "" || submission == "" || task == "" {
			return 0, domain.Invalid
		}
		sub, err := r.Submission(scope, submission)
		if err != nil {
			return 0, err
		}
		if sub.TaskID != task {
			return 0, domain.PreconditionFailed
		}
		q := domain.PageQuery{Limit: 100}
		for {
			page, err := r.Reviews(scope, task, q)
			if err != nil {
				return 0, err
			}
			found := false
			for _, item := range page.Items {
				if item.ID == review && item.SubmissionID == submission && item.Outcome == domain.ReviewAccepted && item.ReviewedBy == domain.LocalUser {
					found = true
					break
				}
			}
			if found {
				break
			}
			if page.NextCursor == "" {
				return 0, domain.PreconditionFailed
			}
			q.Before = page.NextCursor
		}
	} else if sequence == 0 {
		return 0, domain.Invalid
	}
	if artifact != nil {
		if _, err := r.ArtifactVersion(scope, *artifact); err != nil {
			return 0, err
		}
	}
	return sequence, nil
}
