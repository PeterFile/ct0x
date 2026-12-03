package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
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
		if session.NativeSessionID == "" {
			return replaceCompaction(tx, events, session, "已建立独立会话并保留原记录")
		}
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
	summary, err := replacementSummary(tx, current)
	if err != nil {
		return current, err
	}
	at := now()
	current.CompactionState, current.UpdatedAt, current.CompactionCompletedAt = domain.CompactionReplaced, at, &at
	current.CompactionError = reason
	replacement := domain.Session{ID: newID(), Scope: current.Scope, MemberID: current.MemberID, ProviderID: current.ProviderID,
		ResumedFromID: current.ID, CompactionState: domain.CompactionIdle, CreatedAt: at, UpdatedAt: at}
	if summary != nil {
		data, err := json.Marshal(summary)
		if err != nil {
			return current, err
		}
		replacement.CompactionSummaryJSON = string(data)
		replacement.CompactedThroughSequence = summary.CoverageAnchor.Sequence
		replacement.CompactedThroughMessageID = summary.CoverageAnchor.ID
	}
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

func replacementSummary(r domain.Reader, session domain.Session) (*contextpack.Summary, error) {
	prior, _, err := sessionSummary(r, session)
	if err != nil || session.DeliveredThroughSequence == 0 {
		return prior, err
	}
	const recentMessages = 8
	page, err := r.History(session.Scope, domain.HistoryQuery{PageQuery: domain.PageQuery{
		Limit: 2 * recentMessages, Before: strconv.FormatInt(session.DeliveredThroughSequence+1, 10),
	}})
	if err != nil || len(page.Items) == 0 {
		return prior, err
	}
	covered := page.Items[min(recentMessages, len(page.Items)-1):]
	if prior != nil {
		for len(covered) > 0 && covered[len(covered)-1].Sequence <= prior.CoverageAnchor.Sequence {
			covered = covered[:len(covered)-1]
		}
	}
	if len(covered) == 0 {
		return prior, nil
	}
	if _, err := sanitizePreparationMessages(r, session.Scope, covered); err != nil {
		return nil, err
	}
	slices.Reverse(covered)
	summary, err := contextpack.Summarize(session.Scope, prior, covered)
	return &summary, err
}

func sessionSummary(r domain.Reader, session domain.Session) (*contextpack.Summary, []domain.Message, error) {
	if session.CompactionSummaryJSON == "" {
		return nil, nil, nil
	}
	var summary contextpack.Summary
	if err := json.Unmarshal([]byte(session.CompactionSummaryJSON), &summary); err != nil {
		return nil, nil, err
	}
	anchor := contextpack.Source{Scope: session.Scope, ID: session.CompactedThroughMessageID, Sequence: session.CompactedThroughSequence}
	if summary.Scope != session.Scope || summary.CoverageAnchor != anchor {
		return nil, nil, nil
	}
	verified := make(map[contextpack.Source]bool, len(summary.Statements))
	evidence := make([]domain.Message, 0, len(summary.Statements))
	kept := summary.Statements[:0]
	var latest contextpack.Source
statements:
	for _, statement := range summary.Statements {
		for _, source := range statement.Sources {
			if source.Scope != session.Scope || source.Sequence > anchor.Sequence {
				continue statements
			}
			if verified[source] {
				continue
			}
			message, err := r.Message(session.Scope, source.ID)
			if errors.Is(err, domain.NotFound) {
				continue statements
			}
			if err != nil {
				return nil, nil, err
			}
			if message.Sequence != source.Sequence {
				continue statements
			}
			verified[source] = true
			evidence = append(evidence, message)
		}
		for _, source := range statement.Sources {
			if source.Sequence > latest.Sequence {
				latest = source
			}
		}
		kept = append(kept, statement)
	}
	if latest.ID == "" {
		return nil, nil, nil
	}
	notices, err := sanitizePreparationMessages(r, session.Scope, evidence)
	if err != nil {
		return nil, nil, err
	}
	for i, statement := range kept {
		for _, source := range statement.Sources {
			n, ok := notices[source.ID]
			if !ok {
				continue
			}
			kept[i].Text = "历史消息原文见来源"
			if len(statement.Sources) == 1 {
				fresh, err := contextpack.Summarize(session.Scope, nil, []domain.Message{{ID: source.ID, Scope: source.Scope, Sequence: source.Sequence,
					Content: preparationNoticeText(n.Title, n.Description, n.Acceptance)}})
				if err != nil {
					return nil, nil, err
				}
				kept[i].Text = fresh.Statements[0].Text
			}
			break
		}
	}
	summary.Statements, summary.CoverageAnchor = kept, latest
	return &summary, evidence, nil
}

func (s *Service) compact(ctx context.Context, session domain.Session) error {
	receipt := domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: session.NativeSessionID}
	var member domain.Member
	allowed, compactErr := view(ctx, s, func(r domain.Reader) (bool, error) {
		var err error
		member, err = r.Member(session.Scope, session.MemberID)
		if err != nil {
			return false, err
		}
		grantRevision, err := artifactGrantRevisionPrefix(r, session.Scope, session.MemberID)
		return strings.HasPrefix(strings.TrimPrefix(session.ContextRevision, "compacted:"), grantRevision), err
	})
	if compactErr == nil && allowed {
		dir := filepath.Join(s.cfg.DataDir, "execution", string(session.ID))
		if err := os.MkdirAll(dir, 0700); err == nil {
			receipt, compactErr = s.provider.Compact(ctx, domain.RunRequest{ProviderID: session.ProviderID, Model: member.Model,
				ThinkingLevel: member.ThinkingLevel, SessionID: session.ID, NativeSessionID: session.NativeSessionID,
				PromptCacheKey: string(session.ID), CWD: dir, Trust: domain.TrustedLocal})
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
		if receipt.State == domain.CompactionFailed && receipt.NativeSessionID == current.NativeSessionID {
			_, err := replaceCompaction(tx, events, current, "已建立独立会话并保留原记录")
			return err
		}
		if compactErr != nil || receipt.State != domain.CompactionCompleted || receipt.NativeSessionID != current.NativeSessionID {
			current.CompactionError = "未收到可核验的原生压缩终态，可建立替代会话"
			current.UpdatedAt = now()
			emit(events, domain.EventSession, current.Scope, current.ID)
			return tx.SaveSession(current)
		}
		at := now()
		current.CompactionState, current.UpdatedAt, current.CompactionCompletedAt = domain.CompactionCompleted, at, &at
		current.ContextRevision = "compacted:" + strings.TrimPrefix(current.ContextRevision, "compacted:")
		if current.CompactionSummaryJSON == "" && current.DeliveredThroughSequence > 0 {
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
