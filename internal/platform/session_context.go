package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/domain"
)

func (s *Service) SessionContext(ctx context.Context, scope domain.Scope, id domain.ID, q domain.PageQuery) (domain.SessionContext, error) {
	return view(ctx, s, func(r domain.Reader) (out domain.SessionContext, err error) {
		if err := requireActiveScope(r, scope); err != nil {
			return out, err
		}
		session, err := r.Session(scope, id)
		if err != nil {
			return out, err
		}
		out.SessionID = id
		out.Window, err = currentSessionWindow(r, session)
		if err != nil {
			return out, err
		}
		out.Page, err = r.SessionCompactions(scope, id, q)
		for i := range out.Items {
			entry := &out.Items[i]
			if entry.RequestID == compactionRequestID(session) {
				entry.State = session.CompactionState
				entry.Unknown = session.CompactionState == domain.CompactionRequested && session.CompactionError != ""
				if session.CompactionCompletedAt != nil {
					entry.FinishedAt = session.CompactionCompletedAt
				}
			}
		}
		return out, err
	})
}

func currentSessionWindow(r domain.Reader, session domain.Session) (*domain.SessionWindow, error) {
	if session.NativeSessionID == "" || session.CompactionState == domain.CompactionRequested ||
		session.CompactionState == domain.CompactionReplaced || strings.HasPrefix(session.ContextRevision, "compacted:") {
		return nil, nil
	}
	window, err := r.LatestContextWindow(session)
	if err != nil {
		return nil, err
	}
	return sessionWindow(window, session.NativeSessionID, contextGeneration(session, session.ContextRevision)), nil
}

func sessionWindow(window *domain.ContextWindowObservation, nativeID, generation string) *domain.SessionWindow {
	if window == nil || window.NativeSessionID != nativeID || nativeID == "" || window.Generation != generation ||
		generation == "" || window.WindowTokens <= 0 || window.Model == "" || window.ObservedAt.IsZero() ||
		(window.Basis != domain.ContextWindowSampled && window.Basis != domain.ContextWindowEstimated) ||
		(window.LatestTokens != nil && *window.LatestTokens < 0) ||
		(window.PeakTokens != nil && (*window.PeakTokens < 0 || window.LatestTokens != nil && *window.PeakTokens < *window.LatestTokens)) {
		return nil
	}
	return &domain.SessionWindow{Model: window.Model, Basis: window.Basis, WindowTokens: window.WindowTokens,
		LatestTokens: window.LatestTokens, PeakTokens: window.PeakTokens, ObservedAt: window.ObservedAt}
}
