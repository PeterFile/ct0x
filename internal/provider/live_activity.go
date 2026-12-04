package provider

import (
	"strings"

	"agentworkspace/internal/domain"
)

type activitySink struct {
	event   func(domain.ProviderEvent) error
	token   string
	pending string
	err     error
}

func (s *activitySink) emit(activity domain.ProviderActivity) error {
	if s.event == nil {
		return nil
	}
	if activity.ReplaceText {
		s.pending = ""
	}
	if activity.Text != "" && s.token != "" {
		text := strings.ReplaceAll(s.pending+activity.Text, s.token, "[已脱敏]")
		tail := min(len(text), len(s.token)-1)
		for tail > 0 && !strings.HasPrefix(s.token, text[len(text)-tail:]) {
			tail--
		}
		s.pending = text[len(text)-tail:]
		activity.Text = text[:len(text)-tail]
	}
	if activity == (domain.ProviderActivity{}) {
		return nil
	}
	s.err = s.event(domain.ProviderEvent{Activity: &activity})
	return s.err
}

func (s *activitySink) tool(key string, kind domain.LiveToolKind, state domain.LiveToolState) error {
	if key == "" || len(key) > 256 {
		return nil
	}
	phase := domain.LiveWorking
	if state == domain.LiveToolPending {
		phase = ""
	}
	return s.emit(domain.ProviderActivity{Phase: phase, Tool: &domain.ProviderToolActivity{
		Key: key, Kind: kind, State: state,
	}})
}
