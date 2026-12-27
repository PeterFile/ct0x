package platform

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"agentworkspace/internal/domain"
)

type directNativeQuestion struct {
	service   *Service
	job       directJob
	plan      directPlan
	ctx       context.Context
	cancel    context.CancelFunc
	run       context.Context
	id        domain.ID
	source    domain.ID
	digest    string
	operation string
	expiresAt *time.Time
	native    string
	accepted  time.Time
	process   domain.ProcessIdentity
}

func (s *Service) openDirectQuestion(ctx, run context.Context, j directJob, plan directPlan, stream *directStream, in domain.NativeQuestion) (domain.NativePrompt, error) {
	var out domain.NativePrompt
	question, operation, err := nativeQuestionPayload(j.turn.Turn, in, in.Key, string(j.turn.SessionID))
	if err != nil {
		return out, err
	}
	source := quotedMessage(j.turn.Scope, j.chat.BotID, domain.SourceMember, questionMessage(question), domain.Message{})
	source.DirectChatID = j.chat.ID
	id := domain.ID(domain.DirectQuestionPrefix + hash(string(j.chat.ID) + "\x00" + string(j.turn.ID) + "\x00" + in.Key)[:32])
	q := &directNativeQuestion{service: s, job: j, plan: plan, run: run, id: id, source: source.ID, operation: operation,
		digest: hash(string(auditPayload(question))), native: stream.native, accepted: stream.accepted, process: stream.process}
	if in.ExpiresAt != nil {
		at := in.ExpiresAt.UTC()
		q.expiresAt = &at
	}
	q.ctx, q.cancel = context.WithCancel(ctx)
	defer func() {
		if out.Ready == nil {
			q.cancel()
			s.directQuestions.CompareAndDelete(id, q)
		}
	}()
	events, err := s.events.Subscribe(q.ctx, domain.Scope{}, "")
	if err != nil {
		return out, err
	}
	err = s.update(q.ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := q.current(tx, true); err != nil {
			return err
		}
		if _, err := tx.InsertDirectMessage(source); err != nil {
			return err
		}
		d := domain.Decision{ID: id, DirectChatID: j.chat.ID, AuthorTurnID: j.turn.ID, SourceMessageID: source.ID,
			Version: 1, Question: question, CreatedAt: source.CreatedAt, ExpiresAt: q.expiresAt}
		if err := tx.InsertDirectQuestion(d); err != nil {
			return err
		}
		if _, exists := s.directQuestions.LoadOrStore(id, q); exists {
			return domain.Conflict
		}
		q.emit(events)
		return nil
	})
	if err != nil {
		return out, err
	}
	ready := make(chan struct{})
	s.wg.Go(func() { q.wait(events, ready) })
	out = domain.NativePrompt{Ready: ready, Claim: q.claim, Record: q.record, Close: q.close}
	return out, nil
}

func (q *directNativeQuestion) emit(events *[]domain.Event) {
	emit(events, domain.EventDecision, domain.Scope{}, q.id)
	emit(events, domain.EventDirectChat, domain.Scope{}, q.job.chat.ID)
}

func (q *directNativeQuestion) current(r domain.Reader, pending bool) error {
	if q.ctx.Err() != nil || q.run.Err() != nil {
		return domain.PreconditionFailed
	}
	j := q.job
	t, err := j.current(r)
	if err != nil {
		return err
	}
	if t.State != domain.RunRunning || t.ProcessExitedAt != nil || t.Process != q.process || t.AcceptedAt == nil ||
		!t.AcceptedAt.Equal(q.accepted) || t.AcceptedNativeID != q.native {
		return domain.PreconditionFailed
	}
	_, next, err := q.service.directSession(q.ctx, r, j, q.plan)
	if err != nil {
		return err
	}
	if next != q.plan.next {
		return domain.PreconditionFailed
	}
	if err := q.service.checkDirectWork(r, j, q.plan); err != nil {
		return err
	}
	if err := checkLaunchProcess(q.ctx, j.node, j.route.ProviderID, j.boot, domain.ProviderEvent{Process: &q.process, Selection: j.status.Selection()}); err != nil {
		return err
	}
	if q.ctx.Err() != nil || q.run.Err() != nil || pending && q.expiresAt != nil && !q.expiresAt.After(now()) {
		return domain.PreconditionFailed
	}
	return nil
}

func (s *Service) activeDirectQuestion(r domain.Reader, d domain.Decision) (*directNativeQuestion, error) {
	current, ok := s.directQuestions.Load(d.ID)
	if !ok {
		return nil, domain.PreconditionFailed
	}
	q := current.(*directNativeQuestion)
	if q.job.chat.ID != d.DirectChatID || q.job.chat.BotID != d.BotID || q.job.turn.ID != d.AuthorTurnID ||
		q.source != d.SourceMessageID || d.Version != 1 || hash(string(auditPayload(d.Question))) != q.digest ||
		(q.expiresAt == nil) != (d.ExpiresAt == nil) || q.expiresAt != nil && !q.expiresAt.Equal(*d.ExpiresAt) {
		return nil, domain.PreconditionFailed
	}
	if err := q.current(r, d.Status == domain.DecisionOpen); err != nil {
		return nil, err
	}
	return q, nil
}

func (q *directNativeQuestion) wait(events <-chan domain.Event, ready chan struct{}) {
	defer func() {
		q.close()
		if ready != nil {
			close(ready)
		}
	}()
	var deadline <-chan time.Time
	if q.expiresAt != nil {
		timer := time.NewTimer(time.Until(*q.expiresAt))
		defer timer.Stop()
		deadline = timer.C
	}
	for {
		select {
		case <-q.ctx.Done():
			return
		case <-q.run.Done():
			return
		case <-deadline:
			deadline = nil
		case e, ok := <-events:
			if !ok {
				return
			}
			if e.EntityID != q.id && e.EntityID != q.job.chat.ID && e.EntityID != q.job.chat.BotID &&
				e.Type != domain.EventProject && e.Type != domain.EventSkill && e.Type != domain.EventProvider && e.Type != domain.EventReset {
				continue
			}
		}
		d, err := view(q.ctx, q.service, func(r domain.Reader) (domain.Decision, error) {
			d, err := r.DirectDecision(q.id)
			if err != nil || d.Status == domain.DecisionWithdrawn {
				return d, err
			}
			_, err = q.service.activeDirectQuestion(r, d)
			return d, err
		})
		if err != nil || d.Status == domain.DecisionWithdrawn {
			return
		}
		if ready != nil && d.Status == domain.DecisionAnswered {
			close(ready)
			ready, deadline = nil, nil
		}
	}
}

func (q *directNativeQuestion) close() {
	if !q.service.directQuestions.CompareAndDelete(q.id, q) {
		return
	}
	q.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := q.service.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		withdrawn, err := tx.WithdrawDirectQuestions(q.job.turn.ID, q.id, now())
		if len(withdrawn) != 0 {
			q.emit(events)
		}
		return err
	})
	if err != nil && !errors.Is(err, domain.NotFound) {
		slog.Warn("撤回私聊提问失败", "decision_id", q.id)
	}
}
