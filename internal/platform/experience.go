package platform

import (
	"context"

	"agentworkspace/internal/domain"
)

func (s *Service) SaveExperience(ctx context.Context, project domain.ID, in domain.ExperienceInput, m domain.Mutation) (domain.ProjectExperience, error) {
	return mutate(ctx, s, "save_experience", domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectExperience, error) {
		var out domain.ProjectExperience
		scope := domain.Scope{ProjectID: project, ChannelID: in.ChannelID, ThreadID: in.ThreadID}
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
		out = domain.ProjectExperience{ID: newID(), ProjectID: project, ExperienceInput: in, ConfirmedAt: at, SelectedAt: at}
		emit(events, domain.EventExperience, scope, out.ID)
		return out, tx.SaveExperience(out)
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

func experienceEvidence(r domain.Reader, scope domain.Scope, message, review, submission, task domain.ID, artifact *domain.ArtifactRef) (int64, error) {
	var sequence int64
	if message != "" {
		m, err := r.Message(scope, message)
		if err != nil {
			return 0, err
		}
		if m.SenderID != domain.LocalUser {
			return 0, domain.Forbidden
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
