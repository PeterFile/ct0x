package platform

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"agentworkspace/internal/domain"
)

type nativeQuestion struct {
	service       *Service
	job           run
	id            domain.ID
	nativeSession string
	operation     string
	process       domain.ProcessIdentity
	expiresAt     *time.Time
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	state         domain.NativeReplyState
}

func nativeQuestionPayload(turn domain.Turn, in domain.NativeQuestion, private ...string) (domain.DecisionQuestion, string, error) {
	var question domain.DecisionQuestion
	text := strings.TrimSpace(in.Text)
	visible := text + string(auditPayload(in.Items))
	if text == "" || strings.TrimSpace(in.Key) == "" || len(in.Key) > 1024 || in.NativeSessionID == "" || len(visible) > maxChatMessageBytes ||
		strings.Contains(visible, turn.ClaimToken) || strings.Contains(visible, in.NativeSessionID) || strings.Contains(visible, string(turn.ID)) {
		return question, "", domain.Invalid
	}
	for _, value := range private {
		if strings.Contains(visible, value) {
			return question, "", domain.Invalid
		}
	}
	if err := validateQuestionItems(in.Items); err != nil {
		return question, "", err
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now()) {
		return question, "", domain.PreconditionFailed
	}
	question = domain.DecisionQuestion{Action: domain.NativeReply, Permission: in.Permission, Text: text, Items: in.Items}
	if in.Permission {
		if len(in.Items) != 0 || len(text) > 4096 {
			return question, "", domain.Invalid
		}
		question.Text = "CLI 请求确认本次操作"
		question.Options = []domain.DecisionOption{
			{Label: "拒绝本次", Effect: string(domain.DenyOnce)},
			{Label: "仅允许本次", Effect: string(domain.AllowOnce)},
		}
		return question, text, nil
	}
	return question, "", nil
}

func (s *Service) openNativeQuestion(ctx context.Context, job run, in domain.NativeQuestion) (domain.NativePrompt, error) {
	var out domain.NativePrompt
	question, operation, err := nativeQuestionPayload(job.turn, in)
	if err != nil {
		return out, err
	}
	id := domain.ID(hash("native-question\x00" + string(job.turn.ID) + "\x00" + in.Key)[:32])
	q := &nativeQuestion{service: s, job: job, id: id, nativeSession: in.NativeSessionID, expiresAt: in.ExpiresAt, operation: operation}
	q.ctx, q.cancel = context.WithCancel(ctx)
	if _, exists := s.nativeQuestions.LoadOrStore(id, q); exists {
		q.cancel()
		return out, domain.Conflict
	}
	defer func() {
		if out.Ready == nil {
			s.nativeQuestions.Delete(id)
			q.cancel()
		}
	}()
	events, err := s.events.Subscribe(q.ctx, job.turn.Scope, "")
	if err != nil {
		return out, err
	}
	err = s.update(q.ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		a, err := q.current(tx)
		if err != nil {
			return err
		}
		q.process = a.turn.Process
		if _, err := tx.Decision(id); err == nil {
			return domain.Conflict
		} else if !errors.Is(err, domain.NotFound) {
			return err
		}
		p, err := policy(tx, a.turn.Scope)
		if err != nil {
			return err
		}
		question.PolicyRevision = p.Revision
		d := domain.Decision{ID: id, Scope: a.turn.Scope, TaskID: a.task.ID, TaskRevision: a.task.Revision,
			OwnerMemberID: a.member.ID, AuthorMemberID: a.member.ID, AuthorTurnID: a.turn.ID, Kind: domain.GeneralDecision,
			Relay: "origin_channel", Status: domain.DecisionOpen, Version: 1, CreatedAt: now(), ExpiresAt: in.ExpiresAt,
			Question: question}
		if a.task.ID != "" {
			d.Relay, d.AssignmentID, d.MandateID, d.AuthorityGeneration = "task_owner", a.task.Assignment.ID, a.task.Mandate.ID, a.task.Mandate.AuthorityGeneration
		}
		d.SubareaID = job.subareaID
		_, err = saveNewDecision(tx, events, d)
		return err
	})
	if err != nil {
		return out, err
	}
	ready := make(chan struct{})
	go q.wait(events, ready)
	out = domain.NativePrompt{Ready: ready, Claim: q.claim, Record: q.record, Close: q.close}
	return out, nil
}

func (q *nativeQuestion) current(r domain.Reader) (access, error) {
	var a access
	if q.ctx.Err() != nil {
		return a, domain.PreconditionFailed
	}
	t, err := r.Turn(q.job.turn.ID)
	if err != nil {
		return a, err
	}
	if t.State != domain.RunRunning || t.AcceptedAt == nil || t.CancelRequestedAt != nil || (q.process.PID != 0 && t.Process != q.process) ||
		t.ClaimToken != q.job.turn.ClaimToken || t.Scope != q.job.turn.Scope || t.MemberID != q.job.member.ID ||
		t.SessionID != q.job.session.ID || t.TaskID != q.job.turn.TaskID || t.WakeupID != q.job.wakeup.ID {
		return a, domain.PreconditionFailed
	}
	session, err := r.MemberSession(t.Scope, t.MemberID, t.TaskID)
	if err != nil {
		return a, err
	}
	if session.ID != t.SessionID || session.Generation != q.job.session.Generation || session.NativeSessionID != q.nativeSession ||
		session.ArchivedAt != nil || session.TaskID != t.TaskID || session.MemberID != t.MemberID {
		return a, domain.PreconditionFailed
	}
	if err := requireActiveScope(r, t.Scope); err != nil {
		return a, err
	}
	if err := checkRunAuthorization(r, q.job); err != nil {
		return a, err
	}
	return memberAccess(r, executionIdentity(t, q.job.wakeup), domain.ToolProposeTaskDecision)
}

func (q *nativeQuestion) wait(events <-chan domain.Event, ready chan<- struct{}) {
	defer close(ready)
	var deadline <-chan time.Time
	if q.expiresAt != nil {
		timer := time.NewTimer(time.Until(*q.expiresAt))
		defer timer.Stop()
		deadline = timer.C
	}
	for {
		select {
		case <-deadline:
			return
		case <-q.ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			if event.EntityID != q.id && event.EntityID != q.job.turn.ID && event.EntityID != q.job.turn.TaskID && event.EntityID != q.job.member.ID {
				continue
			}
			err := q.service.read(q.ctx, func(r domain.Reader) error {
				d, err := r.Decision(q.id)
				if err != nil {
					return err
				}
				if d.Status != domain.DecisionOpen {
					return domain.PreconditionFailed
				}
				_, err = q.current(r)
				return err
			})
			if err != nil {
				return
			}
		}
	}
}

func (s *Service) checkNativeReply(tx domain.Transaction, d domain.Decision, in domain.AnswerInput) error {
	if d.Kind != domain.GeneralDecision || len(in.Text) > maxChatMessageBytes || in.MemberID != "" || in.Permanent || (in.OptionIndex != nil) != d.Question.Permission {
		return domain.Invalid
	}
	return s.activeNativeQuestion(tx, d)
}

func (s *Service) activeNativeQuestion(r domain.Reader, d domain.Decision) error {
	active, ok := s.nativeQuestions.Load(d.ID)
	if !ok {
		return domain.PreconditionFailed
	}
	q := active.(*nativeQuestion)
	if (q.operation != "") != d.Question.Permission || q.job.turn.ID != d.AuthorTurnID || q.job.turn.Scope != d.Scope || d.AuthorMemberID != d.OwnerMemberID || d.OwnerMemberID != q.job.member.ID {
		return domain.PreconditionFailed
	}
	_, err := q.current(r)
	return err
}

func (q *nativeQuestion) claim(ctx context.Context) (domain.NativeAnswer, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out domain.NativeAnswer
	if q.state != "" {
		return out, domain.Conflict
	}
	err := q.service.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		d, err := tx.Decision(q.id)
		if err != nil {
			return err
		}
		if d.Status != domain.DecisionAnswered || d.Question.Action != domain.NativeReply || d.AuthorTurnID != q.job.turn.ID || (d.ExpiresAt != nil && !d.ExpiresAt.After(now())) {
			return domain.PreconditionFailed
		}
		if _, err := q.current(tx); err != nil {
			return err
		}
		p, err := policy(tx, d.Scope)
		if err != nil {
			return err
		}
		if p.Revision != d.Question.PolicyRevision {
			return domain.PreconditionFailed
		}
		if d.Question.Permission {
			index := d.AnswerOptionIndex
			if q.operation == "" || index == nil || *index < 0 || *index >= len(d.Question.Options) {
				return domain.PreconditionFailed
			}
			out.Permission = domain.NativePermission(d.Question.Options[*index].Effect)
			if out.Permission != domain.AllowOnce && out.Permission != domain.DenyOnce {
				return domain.PreconditionFailed
			}
		} else {
			out = domain.NativeAnswer{Text: d.AnswerText, Answers: d.Answers}
		}
		return q.audit(tx, events, d, domain.NativeSending)
	})
	if err != nil {
		return domain.NativeAnswer{}, err
	}
	q.state = domain.NativeSending
	return out, nil
}

func (q *nativeQuestion) record(ctx context.Context, state domain.NativeReplyState) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !(q.state == domain.NativeSending && state == domain.NativeReceived || q.state == domain.NativeReceived && state == domain.NativeResumed) {
		return domain.PreconditionFailed
	}
	err := q.service.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		d, err := tx.Decision(q.id)
		if err != nil {
			return err
		}
		if d.Status != domain.DecisionAnswered || d.AuthorTurnID != q.job.turn.ID {
			return domain.PreconditionFailed
		}
		if _, err := q.current(tx); err != nil {
			return err
		}
		return q.audit(tx, events, d, state)
	})
	if err == nil {
		q.state = state
	}
	return err
}

func (q *nativeQuestion) audit(tx domain.Transaction, events *[]domain.Event, d domain.Decision, state domain.NativeReplyState) error {
	emit(events, domain.EventDecision, d.Scope, q.id)
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: d.Scope, ActorID: domain.Platform, EntityType: "decision", EntityID: q.id,
		Type: "native_reply_" + string(state), Payload: auditPayload(map[string]any{"answer_id": d.AnswerID, "turn_id": d.AuthorTurnID, "session_id": q.job.session.ID,
			"generation": q.job.session.Generation}), CreatedAt: now()})
}

func (q *nativeQuestion) close() {
	if !q.service.nativeQuestions.CompareAndDelete(q.id, q) {
		return
	}
	q.cancel()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := q.service.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		d, err := tx.Decision(q.id)
		if err != nil || d.Status != domain.DecisionOpen {
			return err
		}
		at := now()
		d.Status, d.WithdrawnAt = domain.DecisionWithdrawn, &at
		emit(events, domain.EventDecision, d.Scope, q.id)
		return tx.SaveDecision(d)
	})
	if err != nil && !errors.Is(err, domain.NotFound) {
		slog.Warn("撤回原生提问失败", "decision_id", q.id, "error", err)
	}
}
