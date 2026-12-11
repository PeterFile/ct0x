package platform

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const experienceWakePrefix = "experience:"

func (s *Service) SaveExperience(ctx context.Context, project domain.ID, in domain.ExperienceInput, m domain.Mutation) (domain.ProjectExperience, error) {
	scope := domain.Scope{ProjectID: project, ChannelID: in.ChannelID}
	return mutate(ctx, s, "save_experience", domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectExperience, error) {
		if err := requireActiveScope(tx, scope); err != nil {
			return domain.ProjectExperience{}, err
		}
		return saveExperience(tx, events, scope, domain.LocalUser, in)
	})
}

func saveExperience(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, actor domain.ID, in domain.ExperienceInput) (domain.ProjectExperience, error) {
	var out domain.ProjectExperience
	original, err := validateExperienceCandidate(tx, scope, in)
	if err != nil {
		return out, err
	}
	evidence, err := readExperienceEvidence(tx, scope, in.ConfirmationMessageID, in.ReviewID, in.SubmissionID, in.TaskID, in.Artifact)
	if err != nil {
		return out, err
	}
	if seq := evidence.message.Sequence; seq != 0 && seq < original.Sequence {
		return out, domain.PreconditionFailed
	}
	at := now()
	if actor == domain.LocalUser {
		return insertExperience(tx, events, scope, newID(), in, at, at)
	}
	if d := evidence.answer; d != nil && d.Question.Action == domain.ConfirmExperience && d.AuthorMemberID == domain.Platform &&
		d.AnswerOptionIndex != nil && *d.AnswerOptionIndex == 0 {
		item, err := tx.Experience(scope.ProjectID, d.ID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return out, err
		}
		if err == nil && reflect.DeepEqual(item.ExperienceInput, in) {
			return item, nil
		}
	}
	if evidence.message.ID == "" && evidence.review.ID != "" && !evidence.review.CreatedAt.Before(original.CreatedAt) &&
		experienceConclusion(evidence.submission.Summary) == experienceConclusion(in.Decision) &&
		(in.Artifact == nil || slices.Contains(evidence.submission.Artifacts, *in.Artifact)) {
		return insertExperience(tx, events, scope, newID(), in, evidence.review.CreatedAt, at)
	}
	return out, domain.Problem{Code: domain.PreconditionFailed, Message: "请使用该经验的用户确认回执或已接纳提交的原摘要"}
}

func validateExperienceCandidate(r domain.Reader, scope domain.Scope, in domain.ExperienceInput) (domain.Message, error) {
	if scope.ChannelID == "" || in.ChannelID != scope.ChannelID ||
		strings.TrimSpace(in.Component) == "" || strings.TrimSpace(in.Problem) == "" || strings.TrimSpace(in.ApplicableVersion) == "" ||
		experienceConclusion(in.Decision) == "" {
		return domain.Message{}, domain.Invalid
	}
	if in.TaskID != "" {
		if _, err := r.Task(scope, in.TaskID); err != nil {
			return domain.Message{}, err
		}
	}
	return experienceMessage(r, scope, in.OriginalMessageID)
}

func insertExperience(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, id domain.ID, in domain.ExperienceInput,
	confirmedAt, selectedAt time.Time) (domain.ProjectExperience, error) {
	out := domain.ProjectExperience{ID: id, ProjectID: scope.ProjectID, ExperienceInput: in, ConfirmedAt: confirmedAt, SelectedAt: selectedAt}
	emit(events, domain.EventExperience, scope, out.ID)
	return out, tx.SaveExperience(out)
}

func memberExperiences(r domain.Reader, a access, query string, q domain.PageQuery) (domain.Page[domain.ProjectExperience], error) {
	page, err := r.Experiences(a.turn.Scope, query, q)
	if err != nil || a.task.ID == "" {
		return page, err
	}
	items := page.Items[:0]
	for _, experience := range page.Items {
		if experience.TaskID != a.task.ID {
			continue
		}
		visible, err := taskExperienceEvidenceVisible(r, a, experience.Artifact, experience.OriginalMessageID, experience.ConfirmationMessageID)
		if err != nil {
			return domain.Page[domain.ProjectExperience]{}, err
		}
		if !visible {
			continue
		}
		if retirement := experience.Retirement; retirement != nil {
			if retirement.TaskID != "" && retirement.TaskID != a.task.ID {
				experience.Retirement = nil
			} else {
				visible, err := taskExperienceEvidenceVisible(r, a, retirement.Artifact, retirement.RetirementMessageID)
				if err != nil {
					return domain.Page[domain.ProjectExperience]{}, err
				}
				if !visible {
					experience.Retirement = nil
				}
			}
		}
		items = append(items, experience)
	}
	page.Items = items
	return page, nil
}

func taskExperienceEvidenceVisible(r domain.Reader, a access, artifact *domain.ArtifactRef, messages ...domain.ID) (bool, error) {
	for _, message := range messages {
		if err := requireTaskHistoryMessage(r, a.turn.Scope, a.task.ID, message); err != nil {
			if errors.Is(err, domain.NotFound) {
				return false, nil
			}
			return false, err
		}
	}
	err := validateExperienceArtifact(r, a.turn.Scope, a.member.ID, a.task, artifact)
	if errors.Is(err, domain.NotFound) || errors.Is(err, domain.Forbidden) {
		return false, nil
	}
	return err == nil, err
}

func recordMemberExperience(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolRecordExperienceInput) (domain.ToolRecordExperienceResult, error) {
	var out domain.ToolRecordExperienceResult
	scope := a.turn.Scope
	if a.delegation != nil || (a.task.ID != "" && in.TaskID != "" && in.TaskID != a.task.ID) {
		return out, domain.Forbidden
	}
	for _, id := range []domain.ID{in.OriginalMessageID, in.ConfirmationMessageID} {
		if err := requireTaskHistoryMessage(tx, scope, a.task.ID, id); err != nil {
			return out, err
		}
	}
	task := a.task
	if task.ID == "" && in.TaskID != "" {
		var err error
		task, err = tx.Task(scope, in.TaskID)
		if err != nil {
			return out, err
		}
	}
	if err := validateExperienceArtifact(tx, scope, a.member.ID, a.task, in.Artifact); err != nil {
		return out, err
	}
	candidate := domain.ExperienceInput{
		ChannelID: scope.ChannelID, Problem: in.Problem, Decision: in.Decision,
		Component: in.Component, ApplicableVersion: in.ApplicableVersion, Conditions: in.Conditions,
		OriginalMessageID: in.OriginalMessageID, ConfirmationMessageID: in.ConfirmationMessageID,
		ReviewID: in.ReviewID, SubmissionID: in.SubmissionID, TaskID: task.ID, Artifact: in.Artifact,
	}
	if in.ConfirmationMessageID == "" && in.ReviewID == "" && in.SubmissionID == "" {
		decision, err := proposeExperienceConfirmation(tx, events, a, task, candidate)
		if err == nil {
			decision.Question.Facts = ""
			out.PendingConfirmation = &decision
		}
		return out, err
	}
	item, err := saveExperience(tx, events, scope, a.member.ID, candidate)
	if err == nil {
		out.ProjectExperience = &item
	}
	return out, err
}

func validateExperienceArtifact(r domain.Reader, scope domain.Scope, member domain.ID, task domain.TaskDetails, ref *domain.ArtifactRef) error {
	if ref == nil {
		return nil
	}
	version, err := r.ArtifactVersion(scope, *ref)
	if err != nil {
		return err
	}
	if taskArtifact(task, version) || (task.ID == "" && version.AuthorID == member) {
		return nil
	}
	refs, err := r.ArtifactReadReferences(scope, member, []domain.ArtifactRef{*ref})
	if err == nil && len(refs) == 0 {
		return domain.Forbidden
	}
	return err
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
		scope := domain.Scope{ProjectID: project, ChannelID: out.ChannelID}
		if err := requireActiveScope(tx, scope); err != nil {
			return out, err
		}
		if in.RetirementMessageID == "" {
			return out, domain.Invalid
		}
		hasWorkEvidence := in.TaskID != "" || in.SubmissionID != "" || in.ReviewID != "" || in.Artifact != nil
		if hasWorkEvidence {
			if in.TaskID == "" || in.SubmissionID == "" || in.ReviewID == "" ||
				in.Artifact == nil || in.Artifact.ArtifactID == "" || in.Artifact.VersionID == "" ||
				strings.TrimSpace(in.ReplacementVersion) == "" {
				return out, domain.Problem{Code: domain.Invalid, Message: "关联任务证据停用经验时，请同时提供替代版本、已接纳提交及其钉选成果版本"}
			}
		}
		evidence, err := readExperienceEvidence(tx, scope, in.RetirementMessageID, in.ReviewID, in.SubmissionID, in.TaskID, in.Artifact)
		if err != nil {
			return out, err
		}
		if hasWorkEvidence && !slices.Contains(evidence.submission.Artifacts, *in.Artifact) {
			return out, domain.Problem{Code: domain.Invalid, Message: "关联任务证据停用经验时，请同时提供替代版本、已接纳提交及其钉选成果版本"}
		}
		if out.ConfirmationMessageID != "" {
			confirmation, err := tx.Message(scope, out.ConfirmationMessageID)
			if err != nil {
				return out, err
			}
			if evidence.message.Sequence <= confirmation.Sequence {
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
		if in.RecipientMemberID == "" {
			return out, domain.Invalid
		}
		if in.ChannelID != "" && in.ChannelID != item.ChannelID {
			return out, domain.Problem{Code: domain.Forbidden, Message: "该经验仅可定向分享给来源频道成员"}
		}
		scope := domain.Scope{ProjectID: project, ChannelID: item.ChannelID}
		if err := requireActiveScope(tx, scope); err != nil {
			return out, err
		}
		member, err := tx.Member(scope, in.RecipientMemberID)
		if err != nil {
			return out, err
		}
		if member.Status != domain.MemberActive || member.TaskID != "" {
			return out, domain.Forbidden
		}
		earlyReview, err := reviewPredatesExperienceDiscussion(tx, item)
		if err != nil {
			return out, err
		}
		if earlyReview {
			return out, domain.Problem{Code: domain.PreconditionFailed, Message: "该经验引用的验收早于原讨论。请重新确认结论后收录经验。"}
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
	earlyReview, err := reviewPredatesExperienceDiscussion(r, item)
	if err != nil || earlyReview {
		return domain.ProjectExperience{}, err
	}
	return item, nil
}

func reviewPredatesExperienceDiscussion(r domain.Reader, item domain.ProjectExperience) (bool, error) {
	if item.ReviewID == "" || item.ConfirmationMessageID != "" || item.ConfirmedAt.Equal(item.SelectedAt) {
		return false, nil
	}
	original, err := r.Message(domain.Scope{ProjectID: item.ProjectID, ChannelID: item.ChannelID}, item.OriginalMessageID)
	if err != nil {
		return false, err
	}
	return item.ConfirmedAt.Before(original.CreatedAt), nil
}

type experienceEvidence struct {
	message    domain.Message
	answer     *domain.Decision
	submission domain.Submission
	review     domain.Review
}

func experienceConclusion(text string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(text), "。"), "."))
}

func humanExperienceAnswer(r domain.Reader, scope domain.Scope, m domain.Message) (*domain.Decision, error) {
	if m.SenderID != domain.LocalUser {
		return nil, domain.Forbidden
	}
	if m.SourceKind == domain.SourceUser {
		return nil, nil
	}
	if m.SourceKind != domain.SourcePolicy || m.ReplyToMessageID == "" {
		return nil, domain.Forbidden
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.DecisionReceipts(scope, q)
		if err != nil {
			return nil, err
		}
		for _, d := range page.Items {
			if d.AnswerMessageID == m.ID && d.SourceMessageID == m.ReplyToMessageID && d.AnswerText == m.Content {
				return &d, nil
			}
		}
		if page.NextCursor == "" {
			return nil, domain.Forbidden
		}
		q.Before = page.NextCursor
	}
}

func experienceMessage(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	m, err := r.Message(scope, id)
	if errors.Is(err, domain.NotFound) {
		return domain.Message{}, domain.Problem{Code: domain.NotFound, Message: "当前频道找不到这条来源消息。"}
	}
	if err != nil {
		return domain.Message{}, err
	}
	return m, nil
}

func readExperienceEvidence(r domain.Reader, scope domain.Scope, message, review, submission, task domain.ID, artifact *domain.ArtifactRef) (experienceEvidence, error) {
	var evidence experienceEvidence
	if message != "" {
		m, err := experienceMessage(r, scope, message)
		if err != nil {
			return evidence, err
		}
		answer, err := humanExperienceAnswer(r, scope, m)
		if err != nil {
			return evidence, err
		}
		evidence.message, evidence.answer = m, answer
	}
	if review != "" || submission != "" {
		if review == "" || submission == "" || task == "" {
			return evidence, domain.Invalid
		}
		sub, err := r.Submission(scope, submission)
		if err != nil {
			return evidence, err
		}
		if sub.TaskID != task {
			return evidence, domain.PreconditionFailed
		}
		for q := (domain.PageQuery{Limit: 100}); ; {
			page, err := r.Reviews(scope, task, q)
			if err != nil {
				return evidence, err
			}
			i := slices.IndexFunc(page.Items, func(item domain.Review) bool {
				return item.ID == review && item.SubmissionID == submission && item.Outcome == domain.ReviewAccepted && item.ReviewedBy == domain.LocalUser
			})
			if i >= 0 {
				evidence.submission, evidence.review = sub, page.Items[i]
				break
			}
			if page.NextCursor == "" {
				return evidence, domain.PreconditionFailed
			}
			q.Before = page.NextCursor
		}
	}
	if artifact != nil {
		if _, err := r.ArtifactVersion(scope, *artifact); err != nil {
			return evidence, err
		}
	}
	return evidence, nil
}
