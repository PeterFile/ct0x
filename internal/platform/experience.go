package platform

import (
	"context"
	"errors"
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
	confirmation, answer, err := experienceConfirmation(tx, scope, in.ConfirmationMessageID)
	if err != nil {
		return out, err
	}
	if seq := confirmation.Sequence; seq != 0 && seq < original.Sequence {
		return out, domain.PreconditionFailed
	}
	at := now()
	if actor == domain.LocalUser {
		return insertExperience(tx, events, scope, newID(), in, at, at)
	}
	if d := answer; d != nil && d.Question.Action == domain.ConfirmExperience && d.AuthorMemberID == domain.Platform &&
		d.AnswerOptionIndex != nil && *d.AnswerOptionIndex == 0 {
		item, err := tx.Experience(scope.ProjectID, d.ID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return out, err
		}
		if err == nil && item.ExperienceInput == in {
			return item, nil
		}
	}
	return out, domain.Problem{Code: domain.PreconditionFailed, Message: "请使用该经验的用户确认回执"}
}

func validateExperienceWork(r domain.Reader, scope domain.Scope, task, report domain.ID) error {
	if report != "" {
		if task == "" {
			return domain.Problem{Code: domain.Invalid, Message: "关联报告时请选择来源任务"}
		}
		_, err := r.WorkReport(scope, task, report)
		return err
	}
	if task != "" {
		_, err := r.Task(scope, task)
		return err
	}
	return nil
}

func validateExperienceCandidate(r domain.Reader, scope domain.Scope, in domain.ExperienceInput) (domain.Message, error) {
	if scope.ChannelID == "" || in.ChannelID != scope.ChannelID ||
		strings.TrimSpace(in.Component) == "" || strings.TrimSpace(in.Problem) == "" || strings.TrimSpace(in.ApplicableVersion) == "" ||
		experienceConclusion(in.Decision) == "" {
		return domain.Message{}, domain.Invalid
	}
	if err := validateExperienceWork(r, scope, in.TaskID, in.ReportID); err != nil {
		return domain.Message{}, err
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
	if err != nil {
		return page, err
	}
	items := page.Items[:0]
	for _, item := range page.Items {
		if err := filterExperience(r, a, &item); err != nil {
			if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
				continue
			}
			return domain.Page[domain.ProjectExperience]{}, err
		}
		items = append(items, item)
	}
	page.Items = items
	return page, nil
}

func filterExperience(r domain.Reader, a access, item *domain.ProjectExperience) error {
	if item.ChannelID != a.turn.ChannelID || item.ProjectID != a.turn.ProjectID || a.task.ID != "" && item.TaskID != a.task.ID {
		return domain.Forbidden
	}
	if err := requireExperienceAccess(r, a, item.TaskID, item.ReportID, item.OriginalMessageID, item.ConfirmationMessageID); err != nil {
		return err
	}
	if ret := item.Retirement; ret != nil {
		err := requireExperienceAccess(r, a, ret.TaskID, ret.ReportID, ret.RetirementMessageID)
		if errors.Is(err, domain.Forbidden) || errors.Is(err, domain.NotFound) {
			item.Retirement = nil
		} else if err != nil {
			return err
		}
	}
	return nil
}

func requireExperienceAccess(r domain.Reader, a access, task, report domain.ID, messages ...domain.ID) error {
	if a.task.ID != "" && task != "" && a.task.ID != task {
		return domain.Forbidden
	}
	for _, message := range messages {
		if err := requireTaskHistoryMessage(r, a.turn.Scope, a.task.ID, message); err != nil {
			return err
		}
	}
	if report == "" {
		return nil
	}
	if task == "" {
		return domain.Invalid
	}
	if !memberAllowsTool(a.member, domain.ToolReadTaskProgress) {
		return domain.Forbidden
	}
	_, err := readTaskProgress(r, a, domain.ToolReadTaskProgressInput{TaskID: task, ReportID: report})
	return err
}

func recordMemberExperience(tx domain.Transaction, events *[]domain.Event, a access, in domain.ToolRecordExperienceInput) (domain.ToolRecordExperienceResult, error) {
	var out domain.ToolRecordExperienceResult
	scope := a.turn.Scope
	if a.delegation != nil || (a.task.ID != "" && in.TaskID != "" && in.TaskID != a.task.ID) {
		return out, domain.Forbidden
	}
	task := a.task
	if task.ID == "" && in.TaskID != "" {
		var err error
		task, err = tx.Task(scope, in.TaskID)
		if err != nil {
			return out, err
		}
	}
	if err := requireExperienceAccess(tx, a, task.ID, in.ReportID, in.OriginalMessageID, in.ConfirmationMessageID); err != nil {
		return out, err
	}
	candidate := domain.ExperienceInput{
		ChannelID: scope.ChannelID, Problem: in.Problem, Decision: in.Decision,
		Component: in.Component, ApplicableVersion: in.ApplicableVersion, Conditions: in.Conditions,
		OriginalMessageID: in.OriginalMessageID, ConfirmationMessageID: in.ConfirmationMessageID,
		TaskID: task.ID, ReportID: in.ReportID,
	}
	if in.ConfirmationMessageID == "" {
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
		if err := validateExperienceWork(tx, scope, in.TaskID, in.ReportID); err != nil {
			return out, err
		}
		message, _, err := experienceConfirmation(tx, scope, in.RetirementMessageID)
		if err != nil {
			return out, err
		}
		source := out.ConfirmationMessageID
		if source == "" {
			source = out.OriginalMessageID
		}
		confirmation, err := tx.Message(scope, source)
		if err != nil {
			return out, err
		}
		if message.Sequence <= confirmation.Sequence {
			return out, domain.PreconditionFailed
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
		if err := filterExperience(tx, access{turn: domain.Turn{Scope: scope}, member: member}, &item); err != nil {
			return out, err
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

func sharedExperience(r domain.Reader, w domain.Wakeup, a access) (domain.ProjectExperience, error) {
	id, shared := strings.CutPrefix(w.Reason, experienceWakePrefix)
	if !shared {
		return domain.ProjectExperience{}, nil
	}
	item, err := r.Experience(w.ProjectID, domain.ID(id))
	if err != nil {
		return item, err
	}
	if err := filterExperience(r, a, &item); err != nil {
		return domain.ProjectExperience{}, err
	}
	return item, nil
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

func experienceConfirmation(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, *domain.Decision, error) {
	if id == "" {
		return domain.Message{}, nil, nil
	}
	m, err := experienceMessage(r, scope, id)
	if err != nil {
		return domain.Message{}, nil, err
	}
	answer, err := humanExperienceAnswer(r, scope, m)
	return m, answer, err
}
