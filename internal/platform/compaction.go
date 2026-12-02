package platform

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

func (s *Service) CompactSession(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.Session, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed || s.runtime == nil {
		return domain.Session{}, domain.Unavailable
	}
	var start bool
	session, err := mutate(ctx, s, "compact_session:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Session, error) {
		session, err := tx.Session(scope, id)
		if err != nil {
			return session, err
		}
		latest, err := tx.MemberSession(session.Scope, session.MemberID)
		if err != nil {
			return session, err
		}
		if latest.ID != id || session.CompactionState == domain.CompactionRequested {
			return session, domain.Conflict
		}
		active, err := tx.ActiveTurns()
		if err != nil {
			return session, err
		}
		for _, turn := range active {
			if turn.MemberID == session.MemberID && turn.Scope == session.Scope {
				return session, domain.Conflict
			}
		}
		at := now()
		session.CompactionRequestedAt, session.UpdatedAt, session.CompactionState = &at, at, domain.CompactionRequested
		session.CompactionCompletedAt, session.CompactionError = nil, ""
		if err := tx.SaveSession(session); err != nil {
			return session, err
		}
		start = true
		emit(events, domain.EventSession, session.Scope, id)
		return session, nil
	})
	if err != nil {
		return session, err
	}
	if !start {
		return view(ctx, s, func(r domain.Reader) (domain.Session, error) { return r.Session(scope, id) })
	}
	s.wg.Go(func() {
		if err := s.compact(s.runtime, session); err != nil {
			slog.Error("会话压缩回执落盘失败", "session_id", session.ID, "error", err)
		}
	})
	return session, nil
}

func (s *Service) compact(ctx context.Context, session domain.Session) error {
	var receipt domain.CompactionReceipt
	if session.NativeSessionID != "" {
		dir := filepath.Join(s.cfg.DataDir, "execution", string(session.ID))
		if err := os.MkdirAll(dir, 0700); err == nil {
			receipt, _ = s.provider.Compact(ctx, domain.RunRequest{ProviderID: session.ProviderID, SessionID: session.ID,
				NativeSessionID: session.NativeSessionID, PromptCacheKey: string(session.ID), CWD: dir, Trust: domain.TrustedLocal})
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := s.update(saveCtx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := tx.Session(session.Scope, session.ID)
		if err != nil {
			return err
		}
		if current.CompactionState != domain.CompactionRequested || !current.CompactionRequestedAt.Equal(*session.CompactionRequestedAt) {
			return domain.PreconditionFailed
		}
		if receipt.State == domain.CompactionRequested {
			current.CompactionError = "未收到压缩终态，等待人工处理"
			emit(events, domain.EventSession, current.Scope, current.ID)
			return tx.SaveSession(current)
		}
		at := now()
		current.UpdatedAt, current.CompactionCompletedAt = at, &at
		if receipt.State == domain.CompactionCompleted && receipt.NativeSessionID == current.NativeSessionID {
			current.CompactionState = domain.CompactionCompleted
			current.ContextRevision = "compacted:" + strings.TrimPrefix(current.ContextRevision, "compacted:")
			if current.DeliveredThroughSequence > 0 {
				sequence := current.DeliveredThroughSequence
				msgs, err := tx.History(current.Scope, domain.HistoryQuery{
					PageQuery: domain.PageQuery{Limit: 1, Before: strconv.FormatInt(sequence+1, 10)}, AfterSequence: sequence - 1,
				})
				if err != nil {
					return err
				}
				if len(msgs.Items) > 0 && msgs.Items[0].Sequence == current.DeliveredThroughSequence {
					current.CompactedThroughMessageID, current.CompactedThroughSequence = msgs.Items[0].ID, msgs.Items[0].Sequence
				}
			}
		} else {
			current.CompactionState = domain.CompactionReplaced
			current.CompactionError = "原生压缩未获确认，已建立独立会话并保留原记录"
			replacement := domain.Session{ID: newID(), Scope: current.Scope, MemberID: current.MemberID, ProviderID: current.ProviderID,
				ResumedFromID: current.ID, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
			if err := tx.SaveSession(replacement); err != nil {
				return err
			}
			emit(events, domain.EventSession, current.Scope, replacement.ID)
		}
		session = current
		emit(events, domain.EventSession, current.Scope, current.ID)
		return tx.SaveSession(current)
	})
	if err == nil && session.CompactionState == domain.CompactionCompleted {
		s.observeProvider(session.ProviderID, func(status *domain.ProviderStatus) { status.Capabilities.Compact = true })
	}
	return err
}
