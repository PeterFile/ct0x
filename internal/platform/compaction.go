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

func (s *Service) RecoverCompaction(ctx context.Context, scope domain.Scope, id domain.ID, m domain.Mutation) (domain.Session, error) {
	return mutate(ctx, s, "recover_compaction:"+string(id), domain.LocalUser, scopeID(scope), m, func(tx domain.Transaction, events *[]domain.Event) (domain.Session, error) {
		session, err := tx.Session(scope, id)
		if err != nil || session.CompactionState == domain.CompactionReplaced {
			return session, err
		}
		if session.CompactionState != domain.CompactionRequested || session.CompactionError == "" {
			return session, domain.PreconditionFailed
		}
		latest, err := tx.MemberSession(session.Scope, session.MemberID)
		if err != nil {
			return session, err
		}
		if latest.ID != id {
			return session, domain.PreconditionFailed
		}
		return replaceCompaction(tx, events, session, "原生压缩终态未知，已建立独立会话并保留原记录")
	})
}

func replaceCompaction(tx domain.Transaction, events *[]domain.Event, current domain.Session, reason string) (domain.Session, error) {
	at := now()
	current.CompactionState, current.UpdatedAt, current.CompactionCompletedAt = domain.CompactionReplaced, at, &at
	current.CompactionError = reason
	replacement := domain.Session{ID: newID(), Scope: current.Scope, MemberID: current.MemberID, ProviderID: current.ProviderID,
		ResumedFromID: current.ID, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
	if err := tx.SaveSession(replacement); err != nil {
		return current, err
	}
	if err := tx.SaveSession(current); err != nil {
		return current, err
	}
	emit(events, domain.EventSession, current.Scope, current.ID)
	emit(events, domain.EventSession, current.Scope, replacement.ID)
	return current, nil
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
		if current.CompactionState != domain.CompactionRequested || current.CompactionRequestedAt == nil ||
			!current.CompactionRequestedAt.Equal(*session.CompactionRequestedAt) {
			return domain.PreconditionFailed
		}
		if receipt.State == domain.CompactionRequested {
			current.CompactionError = "未收到压缩终态，可建立替代会话"
			current.UpdatedAt = now()
			emit(events, domain.EventSession, current.Scope, current.ID)
			return tx.SaveSession(current)
		}
		if receipt.State != domain.CompactionCompleted || receipt.NativeSessionID != current.NativeSessionID {
			_, err := replaceCompaction(tx, events, current, "原生压缩未获确认，已建立独立会话并保留原记录")
			return err
		}
		at := now()
		current.CompactionState, current.UpdatedAt, current.CompactionCompletedAt = domain.CompactionCompleted, at, &at
		current.ContextRevision = "compacted:" + strings.TrimPrefix(current.ContextRevision, "compacted:")
		if current.DeliveredThroughSequence > 0 {
			sequence := current.DeliveredThroughSequence
			msgs, err := tx.History(current.Scope, domain.HistoryQuery{
				PageQuery: domain.PageQuery{Limit: 1, Before: strconv.FormatInt(sequence+1, 10)}, AfterSequence: sequence - 1,
			})
			if err != nil {
				return err
			}
			if len(msgs.Items) > 0 && msgs.Items[0].Sequence == sequence {
				current.CompactedThroughMessageID, current.CompactedThroughSequence = msgs.Items[0].ID, sequence
			}
		}
		emit(events, domain.EventSession, current.Scope, current.ID)
		if err := tx.SaveSession(current); err != nil {
			return err
		}
		if receipt.Provider != nil && receipt.Provider.Selection.ID == current.ProviderID {
			return observeProvider(tx, events, *receipt.Provider, domain.AdapterCapabilities{Compact: true})
		}
		return nil
	})
	return err
}
