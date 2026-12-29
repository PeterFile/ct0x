package platform

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func (s *Service) DecisionReceipts(ctx context.Context, scope domain.Scope, q domain.PageQuery) (domain.Page[domain.Decision], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.Decision], error) { return r.DecisionReceipts(scope, q) })
}

func saveProposedDecision(tx domain.Transaction, events *[]domain.Event, d domain.Decision) (domain.Decision, error) {
	current, err := tx.MatchingPendingDecision(d)
	switch {
	case err == nil:
		if reflect.DeepEqual(d.Question, current.Question) {
			if d.OwnerMemberID != current.OwnerMemberID {
				if err := recordDecisionReport(tx, events, current, d); err != nil {
					return d, err
				}
			}
			return current, nil
		}
		current.Question = d.Question
		current.Version++
		d = current
	case errors.Is(err, domain.NotFound):
		return saveNewDecision(tx, events, d)
	default:
		return d, err
	}
	emit(events, domain.EventDecision, d.Scope, d.ID)
	return d, tx.SaveDecision(d)
}

func saveNewDecision(tx domain.Transaction, events *[]domain.Event, d domain.Decision) (domain.Decision, error) {
	var taskID domain.ID
	if d.Kind == domain.GeneralDecision {
		taskID = d.TaskID
	}
	source, err := insertMessage(tx, events, domain.Message{ID: newID(), Scope: d.Scope, TaskID: taskID, SubareaID: d.SubareaID, SenderID: d.AuthorMemberID, SourceKind: domain.SourceMember, Content: questionMessage(d.Question), CreatedAt: now()})
	if err != nil {
		return d, err
	}
	d.SourceMessageID = source.ID
	if taskID != "" {
		if err := linkTaskMessage(tx, d.Scope, taskID, source.ID, d.AuthorMemberID, "decision_question"); err != nil {
			return d, err
		}
	}
	emit(events, domain.EventDecision, d.Scope, d.ID)
	return d, tx.SaveDecision(d)
}

func recordDecisionReport(tx domain.Transaction, events *[]domain.Event, current, proposed domain.Decision) error {
	_, err := tx.CurrentDecisionReport(current.ID, proposed.AuthorMemberID)
	if !errors.Is(err, domain.NotFound) {
		return err
	}
	source, err := insertMessage(tx, events, domain.Message{ID: newID(), Scope: proposed.Scope, SubareaID: proposed.SubareaID, SenderID: proposed.AuthorMemberID, SourceKind: domain.SourceMember, Content: questionMessage(proposed.Question), CreatedAt: now()})
	if err != nil {
		return err
	}
	return tx.InsertDecisionReport(domain.DecisionReport{DecisionID: current.ID, DecisionVersion: current.Version,
		MemberID: proposed.AuthorMemberID, TurnID: proposed.AuthorTurnID, SourceMessageID: source.ID})
}

func reconcileStaleDecisions(tx domain.Transaction, events *[]domain.Event) error {
	type target struct {
		kind domain.EventType
		id   domain.ID
	}
	seen := make(map[target]struct{})
	for _, event := range *events {
		if event.Type != domain.EventTask && event.Type != domain.EventMember {
			continue
		}
		key := target{event.Type, event.EntityID}
		if _, handled := seen[key]; handled {
			continue
		}
		seen[key] = struct{}{}
		if event.Type == domain.EventMember {
			changed, err := tx.ReconcileMemberDecisions(event.Scope, event.EntityID, event.At)
			if err != nil {
				return err
			}
			for _, d := range changed {
				emit(events, domain.EventDecision, d.Scope, d.ID)
			}
			continue
		}
		changed, err := tx.WithdrawStaleTaskDecisions(event.Scope, event.EntityID, event.At)
		if err != nil {
			return err
		}
		if changed {
			emit(events, domain.EventDecision, event.Scope, event.EntityID)
		}
	}
	return nil
}

func bindNativePermission(q domain.DecisionQuestion, in *domain.AnswerInput) error {
	if !q.Permission {
		if in.Permission != "" {
			return domain.Invalid
		}
		return nil
	}
	if q.Action != domain.NativeReply || in.ChatSource != nil || in.Text != "" || in.OptionIndex != nil || len(in.Answers) != 0 ||
		in.MemberID != "" || in.Permanent || (in.Permission != domain.AllowOnce && in.Permission != domain.DenyOnce) {
		return domain.Invalid
	}
	for i, opt := range q.Options {
		if opt.Effect == string(in.Permission) {
			in.OptionIndex = &i
			return nil
		}
	}
	return domain.Invalid
}

func (s *Service) AnswerDecision(ctx context.Context, id domain.ID, in domain.AnswerInput, m domain.Mutation) (domain.Decision, error) {
	if strings.HasPrefix(string(id), domain.DirectQuestionPrefix) {
		return s.answerDirectQuestion(ctx, id, in, m)
	}
	if in.DirectSource != nil {
		return domain.Decision{}, domain.Invalid
	}
	return mutate(ctx, s, "answer_decision", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.Decision, error) {
		d, err := tx.Decision(id)
		if err != nil {
			return d, err
		}
		if err := requireActiveScope(tx, d.Scope); err != nil {
			return d, err
		}
		if d.Version != in.Version || (d.Status != domain.DecisionOpen && d.Status != domain.DecisionAnswered) {
			return d, domain.PreconditionFailed
		}
		if err := bindNativePermission(d.Question, &in); err != nil {
			return d, err
		}
		quote := domain.Message{ID: d.SourceMessageID}
		if in.ChatSource != nil {
			if d.Kind != domain.GeneralDecision || d.OwnerMemberID == "" || (d.Question.Action != "" && d.Question.Action != "native_reply") ||
				in.ChatSource.Scope != d.Scope || (in.ChatSource.SubareaID != "" && in.ChatSource.SubareaID != d.SubareaID) || in.ChatSource.MessageID != d.SourceMessageID {
				return d, domain.PreconditionFailed
			}
			if len(in.Answers) > 0 || in.OptionIndex != nil || in.MemberID != "" || in.Permanent ||
				len(in.Text) > maxChatMessageBytes || strings.TrimSpace(in.Text) == "" {
				return d, domain.Invalid
			}
			quote, err = tx.Message(d.Scope, d.SourceMessageID)
			if err != nil {
				return d, err
			}
			if quote.SourceKind != domain.SourceMember || quote.SenderID != d.AuthorMemberID {
				return d, domain.PreconditionFailed
			}
			in.ChatSource = nil
		}
		if len(d.Question.Items) != 0 || len(in.Answers) != 0 {
			in, err = bindQuestionAnswers(d.Question.Items, in)
			if err != nil {
				return d, err
			}
		}
		if d.Status == domain.DecisionAnswered {
			return replayDecisionAnswer(tx, d, in)
		}
		if d.ExpiresAt != nil && !d.ExpiresAt.After(now()) {
			return d, domain.PreconditionFailed
		}
		if d.OwnerMemberID != "" && d.Kind != domain.HandoverDecision {
			owner, err := tx.Member(d.Scope, d.OwnerMemberID)
			if err != nil && !errors.Is(err, domain.NotFound) {
				return d, err
			}
			if owner.Status != domain.MemberActive {
				return d, domain.PreconditionFailed
			}
		}
		p, err := policy(tx, d.Scope)
		if err != nil {
			return d, err
		}
		if p.Revision != d.Question.PolicyRevision {
			return d, domain.PreconditionFailed
		}
		var t domain.TaskDetails
		if d.TaskID != "" {
			t, err = tx.Task(d.Scope, d.TaskID)
			if err != nil {
				return d, err
			}
			if t.Revision != d.TaskRevision || t.Status == domain.TaskCancelled || t.Status == domain.TaskCompleted ||
				(d.MandateID != "" && (t.Mandate == nil || t.Mandate.ID != d.MandateID || t.Mandate.AuthorityGeneration != d.AuthorityGeneration)) ||
				(d.AssignmentID != "" && d.Kind != domain.HandoverDecision && (t.Assignment == nil || t.Assignment.ID != d.AssignmentID)) {
				return d, domain.PreconditionFailed
			}
		}
		var option domain.DecisionOption
		if in.OptionIndex != nil {
			i := *in.OptionIndex
			if i < 0 || i >= len(d.Question.Options) {
				return d, domain.Invalid
			}
			option = d.Question.Options[i]
		}
		text := strings.TrimSpace(in.Text)
		if text == "" {
			text = option.Label
		}
		if text == "" && in.MemberID != "" {
			text = "确认交接"
		}
		if text == "" {
			return d, domain.Invalid
		}
		if d.Kind == domain.GeneralDecision && d.Question.Action == "" && option.Label != "" && option.Label != text {
			text = option.Label + "，" + text
		}
		reply := quotedMessage(d.Scope, domain.LocalUser, domain.SourcePolicy, text, quote)
		reply.TaskID, reply.SubareaID = d.TaskID, d.SubareaID
		answer, err := insertMessage(tx, events, reply)
		if err != nil {
			return d, err
		}

		if d.TaskID != "" && d.Question.Action != domain.HandoverTask {
			if err := linkTaskMessage(tx, d.Scope, d.TaskID, answer.ID, domain.LocalUser, "decision_answer"); err != nil {
				return d, err
			}
		}
		worker := option.MemberID
		if in.MemberID != "" {
			worker = in.MemberID
		}
		switch d.Question.Action {
		case domain.NativeReply:
			if err := s.checkNativeReply(tx, d, in); err != nil {
				return d, err
			}
		case domain.ChooseOwner:
			if option.Effect == "dismiss" && in.MemberID == "" {
				break
			}
			if option.Effect != "assign" || worker == "" || worker != option.MemberID || d.Question.RequestedTask == nil {
				return d, domain.Invalid
			}
			source, err := authoritySourceCurrent(tx, d.Scope, d.SourceMessageID)
			if err != nil {
				return d, err
			}
			request := *d.Question.RequestedTask
			if err := checkApprovedTaskText(tx, source, request); err != nil {
				return d, err
			}
			workers, err := availableWorkers(tx, d.Scope, p, []domain.ID{worker})
			if err != nil {
				return d, err
			}
			if len(workers) != 1 {
				return d, domain.Problem{Code: domain.PreconditionFailed, Message: "原成员暂时无法接单，请重新选择负责人"}
			}
			request.AssigneeMemberID = worker
			task, err := admitTask(tx, events, p, request, answer, admissionAuthority{source: answer.ID, kind: domain.ExplicitAuthority, generation: 1})
			if err != nil {
				return d, err
			}
			if err := attachPublicationOwner(tx, events, source, task, remote.DeviceID(ctx) == ""); err != nil {
				return d, err
			}
		case domain.HandoverTask:
			if err := s.answerTaskHandover(tx, events, d, p, t, option, in, answer, worker); err != nil {
				return d, err
			}
		default:
			if d.OwnerMemberID != "" {
				if _, err := enqueue(tx, events, answer, d.OwnerMemberID, domain.Wakeup{Reason: "decision_answer", TaskID: d.TaskID, AssignmentID: d.AssignmentID}); err != nil {
					return d, err
				}
			}
		}
		d.Answers = in.Answers
		d.Status, d.AnswerID, d.AnswerText, d.AnswerOptionIndex, d.AnswerMessageID, d.AnsweredAt = domain.DecisionAnswered, newID(), text, in.OptionIndex, answer.ID, &answer.CreatedAt
		d.AnswerProgress = domain.AnswerSaved
		emit(events, domain.EventDecision, d.Scope, id)
		if err := tx.SaveDecision(d); err != nil {
			return d, err
		}
		if err := recordDecisionAnswer(tx, d, in); err != nil {
			return d, err
		}
		if d.Kind == domain.GeneralDecision && d.Question.Action == "" && d.Relay == "task_owner" &&
			d.OwnerMemberID == t.AssigneeMemberID && d.AuthorMemberID == d.OwnerMemberID && d.AuthorTurnID != "" &&
			d.AssignmentID != "" && d.MandateID != "" {
			_, err := retryExecutorOnInput(tx, events, t, answer, d.AuthorTurnID)
			return d, err
		}
		if d.Question.Action == domain.HandoverTask && option.Effect == "dismiss" {
			return d, completeTaskIfReady(tx, events, d.Scope, d.TaskID)
		}
		return d, nil
	})
}

func publishPolicyChange(tx domain.Transaction, events *[]domain.Event, p domain.Policy) error {
	withdrawn, err := tx.WithdrawStalePolicyDecisions(p.Scope, p.CreatedAt)
	if err != nil {
		return err
	}
	emit(events, domain.EventPolicy, p.Scope, p.ID)
	for _, d := range withdrawn {
		emit(events, domain.EventDecision, d.Scope, d.ID)
	}
	return nil
}

func defaultPolicyLimits(in *domain.PolicyInput) {
	if in.MaxMembers == 0 {
		in.MaxMembers = 20
	}
}

func seedTask(tx domain.Transaction, events *[]domain.Event, scope domain.Scope, t domain.Task, a domain.Assignment, source domain.Message) error {
	if err := linkTaskOrigin(tx, scope, t.ID, source); err != nil {
		return err
	}
	if err := tx.InsertContextFact(domain.ContextFact{Scope: scope, TaskID: t.ID, TaskRevision: t.Revision, Revision: 1, Kind: domain.FactGoal,
		Content: t.Title, SourceMessageID: source.ID, SourceSequence: source.Sequence, ConfirmedAt: now()}); err != nil {
		return err
	}
	emit(events, domain.EventTask, scope, t.ID)
	if a.ID == "" {
		return nil
	}
	notice := source
	if source.SourceKind != domain.SourcePlatform || source.SenderID != domain.Platform {
		var err error
		notice, err = recordAnnouncement(tx, events, scope, t.ID, domain.Platform, domain.SourcePlatform, "已安排任务："+t.Title)
		if err != nil {
			return err
		}
	}
	_, err := enqueue(tx, events, notice, a.MemberID, domain.Wakeup{Reason: "authorized_work", TaskID: t.ID, AssignmentID: a.ID})
	return err
}

func decisionAnswerRecord(d domain.Decision, in domain.AnswerInput) domain.IdempotencyRecord {
	if len(in.Answers) > 0 {
		in.Text = ""
	}
	return domain.IdempotencyRecord{Operation: "record_decision_answer", ActorID: domain.LocalUser, ScopeID: d.ID, Key: "answer",
		PayloadSHA256: hash(string(auditPayload(in))), CreatedAt: now()}
}

func recordDecisionAnswer(tx domain.Transaction, d domain.Decision, in domain.AnswerInput) error {
	record := decisionAnswerRecord(d, in)
	if _, err := tx.ReserveIdempotency(record); err != nil {
		return err
	}
	record.Result = auditPayload(d)
	return tx.CompleteIdempotency(record)
}

func replayDecisionAnswer(r domain.Reader, d domain.Decision, in domain.AnswerInput) (domain.Decision, error) {
	record, err := r.Idempotency(decisionAnswerRecord(d, in))
	if err != nil || record == nil {
		return d, domain.PreconditionFailed
	}
	return d, nil
}
