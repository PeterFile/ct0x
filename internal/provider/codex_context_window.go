package provider

import (
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type codexTokenUsage struct {
	Total *codexUsage
	Last  *struct {
		codexUsage
		TotalTokens *int64
	}
	ModelContextWindow *int64
}

type codexContextWindow struct {
	window, latest, peak int64
	at                   time.Time
}

func (s *codexContextWindow) record(usage codexTokenUsage) {
	if usage.ModelContextWindow == nil || *usage.ModelContextWindow <= 0 ||
		usage.Last == nil || usage.Last.TotalTokens == nil || *usage.Last.TotalTokens < 0 {
		s.window = 0
		return
	}
	s.window, s.latest = *usage.ModelContextWindow, *usage.Last.TotalTokens
	s.peak = max(s.peak, s.latest)
	s.at = time.Now().UTC()
}

func (s codexContextWindow) observation(thread, generation, model string) *domain.ContextWindowObservation {
	if s.window <= 0 || thread == "" || generation == "" || model == "" {
		return nil
	}
	return &domain.ContextWindowObservation{
		NativeSessionID: thread, Generation: generation, Model: model, Basis: domain.ContextWindowSampled,
		WindowTokens: s.window, LatestTokens: &s.latest, PeakTokens: &s.peak, ObservedAt: s.at,
	}
}

func codexObservedModel(response, thread string) string {
	if response != "" && thread != "" && response != thread {
		return ""
	}
	model := response
	if model == "" {
		model = thread
	}
	if strings.TrimSpace(model) != model {
		return ""
	}
	return model
}
