package platform

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

const experienceWakePrefix = "experience:"

func (s *Service) SaveExperience(ctx context.Context, project domain.ID, in domain.ExperienceInput, m domain.Mutation) (domain.ProjectExperience, error) {
	scope := domain.Scope{ProjectID: project, ChannelID: in.ChannelID, ThreadID: in.ThreadID}
	return mutate(ctx, s, "save_experience", domain.LocalUser, project, m, func(tx domain.Transaction, events *[]domain.Event) (domain.ProjectExperience, error) {
		if err := requireActiveScope(tx, scope); err != nil {
			return domain.ProjectExperience{}, err
		}
		return saveExperience(tx, events, scope, domain.LocalUser, in)
	})
}

func saveExperience(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, actor domain.ID, in domain.ExperienceInput) (domain.ProjectExperience, error) {
	var out domain.ProjectExperience
	if scope.ThreadID == "" || in.Component == "" || in.Problem == "" || in.Decision == "" {
		return out, domain.Invalid
	}
	original, err := experienceMessage(tx, scope, in.OriginalMessageID)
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
	confirmedAt := at
	if actor != domain.LocalUser {
		confirmedAt = evidence.confirmedAt(in, original)
		if confirmedAt.IsZero() {
			return out, domain.Problem{Code: domain.PreconditionFailed, Message: "请引用明确确认此结论的消息或已接纳提交的原摘要"}
		}
	}
	out = domain.ProjectExperience{ID: newID(), ProjectID: scope.ProjectID, ExperienceInput: in, ConfirmedAt: confirmedAt, SelectedAt: at}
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
	return saveExperience(tx, events, scope, a.member.ID, domain.ExperienceInput{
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
		if in.ThreadID == "" || in.RecipientMemberID == "" || in.ThreadID == item.ThreadID {
			return out, domain.Invalid
		}
		scope := domain.Scope{ProjectID: project, ChannelID: item.ChannelID, ThreadID: in.ThreadID}
		if err := requireActiveScope(tx, scope); err != nil {
			return out, err
		}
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

func (e experienceEvidence) confirmedAt(in domain.ExperienceInput, original domain.Message) time.Time {
	decision := experienceConclusion(in.Decision)
	if decision == "" {
		return time.Time{}
	}
	if e.message.ID == "" {
		if !e.review.CreatedAt.Before(original.CreatedAt) && experienceConclusion(e.submission.Summary) == decision {
			return e.review.CreatedAt
		}
		return time.Time{}
	}
	if reply := e.message.ReplyToMessageID; reply != "" && reply != original.ID {
		return time.Time{}
	}
	if answer := e.answer; answer != nil && (answer.Kind != domain.GeneralDecision || answer.Question.Action != "" ||
		answer.AnswerOptionIndex != nil || (answer.TaskID != "" && answer.TaskID != in.TaskID)) {
		return time.Time{}
	}
	if confirmsExperienceConclusion(e.message.Content, decision) {
		return e.message.CreatedAt
	}
	return time.Time{}
}

func experienceConclusion(text string) string {
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(text), "。"), "."))
}

func confirmsExperienceConclusion(text, decision string) bool {
	text = strings.TrimSpace(text)
	if strings.ContainsAny(text, "?？") {
		return false
	}
	for _, marker := range []string{"我确认", "确认", "我决定", "决定", "我同意", "同意"} {
		if body, ok := strings.CutPrefix(text, marker); ok {
			body = experienceConclusion(strings.TrimLeft(strings.TrimSpace(body), "：:"))
			return body == decision && !strings.HasPrefix(body, "是否")
		}
	}
	return false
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
		return domain.Message{}, domain.Problem{Code: domain.NotFound, Message: "当前话题找不到这条来源消息。请选择当前话题中的消息。"}
	}
	if err != nil {
		return domain.Message{}, err
	}
	if m.ThreadID != scope.ThreadID {
		return domain.Message{}, domain.Problem{Code: domain.PreconditionFailed, Message: "这条消息最初发布在其他话题。请选择原本发布在当前话题的消息。"}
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
		sub, err := r.SubmissionInThread(scope, submission)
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
	} else if evidence.message.ID == "" {
		return evidence, domain.Invalid
	}
	if artifact != nil {
		if _, err := r.ArtifactVersion(scope, *artifact); err != nil {
			return evidence, err
		}
	}
	return evidence, nil
}
