package platform

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"agentworkspace/internal/domain"
)

func bindDirectAnswer(question domain.DecisionQuestion, in domain.AnswerInput) (domain.AnswerInput, error) {
	if in.ChatSource != nil || in.MemberID != "" || in.Permanent || in.OptionIndex != nil ||
		len(in.Text) > maxChatMessageBytes || in.Text != "" && len(in.Answers) != 0 {
		return in, domain.Invalid
	}
	if err := bindNativePermission(question, &in); err != nil {
		return in, err
	}
	if question.Permission {
		in.Text = question.Options[*in.OptionIndex].Label
		return in, nil
	}
	if len(in.Answers) > 0 {
		return bindQuestionAnswers(question.Items, in)
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		return in, domain.Invalid
	}
	return in, nil
}

func (s *Service) answerDirectQuestion(ctx context.Context, id domain.ID, in domain.AnswerInput, m domain.Mutation) (domain.Decision, error) {
	var d domain.Decision
	if in.DirectSource == nil || in.DirectSource.DirectChatID == "" || in.DirectSource.MessageID == "" {
		return d, domain.Invalid
	}
	result, err := guardedMutation(ctx, s, "answer_decision", domain.LocalUser, id, m, func(tx domain.Transaction) error {
		c, err := s.directChat(tx, in.DirectSource.DirectChatID)
		if err != nil {
			return err
		}
		d, err = tx.DirectDecision(id)
		if err != nil {
			return err
		}
		if d.DirectChatID != c.ID || d.BotID != c.BotID || d.SourceMessageID != in.DirectSource.MessageID ||
			d.Version != in.Version || d.Status == domain.DecisionWithdrawn {
			return domain.PreconditionFailed
		}
		in, err = bindDirectAnswer(d.Question, in)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.Decision, error) {
		if d.Status == domain.DecisionAnswered {
			return replayDecisionAnswer(tx, d, in)
		}
		q, err := s.activeDirectQuestion(tx, d)
		if err != nil {
			return d, err
		}
		source, err := tx.DirectMessage(d.DirectChatID, d.SourceMessageID)
		if err != nil {
			return d, err
		}
		if source.SenderID != d.BotID || source.SourceKind != domain.SourceMember || source.Content != questionMessage(d.Question) {
			return d, domain.PreconditionFailed
		}
		answer := quotedMessage(d.Scope, domain.LocalUser, domain.SourceUser, in.Text, source)
		answer.DirectChatID = d.DirectChatID
		if _, err := tx.InsertDirectMessage(answer); err != nil {
			return d, err
		}
		d.Status, d.AnswerID, d.AnswerMessageID, d.AnsweredAt = domain.DecisionAnswered, newID(), answer.ID, &answer.CreatedAt
		d.AnswerText, d.AnswerOptionIndex, d.Answers, d.AnswerProgress = in.Text, in.OptionIndex, in.Answers, domain.AnswerSaved
		if err := tx.AnswerDirectQuestion(d); err != nil {
			return d, err
		}
		q.emit(events)
		return d, recordDecisionAnswer(tx, d, in)
	})
	if err != nil {
		return domain.Decision{}, err
	}
	if result.ID != id || result.AnswerID == "" || result.AnswerID != d.AnswerID || result.AnswerMessageID != d.AnswerMessageID ||
		result.DirectChatID != d.DirectChatID || result.SourceMessageID != d.SourceMessageID || result.Version != in.Version ||
		result.AnswerText != in.Text || !reflect.DeepEqual(result.Answers, in.Answers) || !reflect.DeepEqual(result.AnswerOptionIndex, in.OptionIndex) {
		return domain.Decision{}, domain.PreconditionFailed
	}
	return d, nil
}

func directNativeAnswer(r domain.Reader, d domain.Decision) (domain.NativeAnswer, error) {
	var out domain.NativeAnswer
	in := domain.AnswerInput{Version: d.Version, DirectSource: &domain.DirectAnswerSource{DirectChatID: d.DirectChatID, MessageID: d.SourceMessageID},
		Text: d.AnswerText, Answers: d.Answers, OptionIndex: d.AnswerOptionIndex}
	if d.Question.Permission {
		i := d.AnswerOptionIndex
		if i == nil || *i < 0 || *i >= len(d.Question.Options) || d.Question.Options[*i].Label != d.AnswerText {
			return out, domain.PreconditionFailed
		}
		in.Permission = domain.NativePermission(d.Question.Options[*i].Effect)
		if in.Permission != domain.AllowOnce && in.Permission != domain.DenyOnce {
			return out, domain.PreconditionFailed
		}
	}
	record, err := r.Idempotency(decisionAnswerRecord(d, in))
	var saved domain.Decision
	if err != nil || record == nil || json.Unmarshal(record.Result, &saved) != nil || saved.AnswerID != d.AnswerID ||
		saved.AnswerMessageID != d.AnswerMessageID || saved.AnswerText != d.AnswerText || saved.AuthorTurnID != d.AuthorTurnID ||
		saved.DirectChatID != d.DirectChatID || saved.SourceMessageID != d.SourceMessageID {
		return out, domain.PreconditionFailed
	}
	if d.Question.Permission {
		out.Permission = in.Permission
	} else {
		out.Text, out.Answers = d.AnswerText, d.Answers
	}
	return out, nil
}

func (q *directNativeQuestion) claim(ctx context.Context) (domain.NativeAnswer, error) {
	return q.advance(ctx, domain.NativeSending)
}

func (q *directNativeQuestion) record(ctx context.Context, state domain.NativeReplyState) error {
	if state != domain.NativeReceived && state != domain.NativeResumed {
		return domain.PreconditionFailed
	}
	_, err := q.advance(ctx, state)
	return err
}

func (q *directNativeQuestion) advance(ctx context.Context, next domain.NativeReplyState) (domain.NativeAnswer, error) {
	var out domain.NativeAnswer
	err := q.service.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		d, err := tx.DirectDecision(q.id)
		if err != nil {
			return err
		}
		if d.Status != domain.DecisionAnswered || d.AnswerID == "" ||
			next == domain.NativeSending && d.ExpiresAt != nil && !d.ExpiresAt.After(now()) {
			return domain.PreconditionFailed
		}
		if next == domain.NativeSending && d.NativeReplyState != "" {
			return domain.Conflict
		}
		if next == domain.NativeReceived && d.NativeReplyState != domain.NativeSending ||
			next == domain.NativeResumed && d.NativeReplyState != domain.NativeReceived {
			return domain.PreconditionFailed
		}
		active, err := q.service.activeDirectQuestion(tx, d)
		if err != nil || active != q {
			return domain.PreconditionFailed
		}
		out, err = directNativeAnswer(tx, d)
		if err != nil {
			return err
		}
		q.emit(events)
		return tx.RecordDirectReply(d, next)
	})
	if err != nil {
		return domain.NativeAnswer{}, err
	}
	return out, nil
}
