package provider

import (
	"testing"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

func TestACPContextWindowReceipt(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		state      domain.RunState
		wantWindow bool
	}{
		{"context-current", domain.RunSucceeded, true},
		{"context-trailing", domain.RunSucceeded, true},
		{"context-foreign", domain.RunSucceeded, false},
		{"context-malformed", domain.RunSucceeded, false},
		{"context-malformed-after", domain.RunSucceeded, false},
		{"context-model-switched", domain.RunSucceeded, false},
		{"context-no-model", domain.RunSucceeded, false},
		{"context-claim-model", domain.RunSucceeded, false},
		{"context-no-generation", domain.RunSucceeded, false},
		{"context-unclean-exit", domain.RunUnknown, false},
		{"context-refusal", domain.RunFailed, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			p, req := genericFixture(t, "acp", tc.mode)
			if tc.mode != "context-no-generation" {
				req.ContextGeneration = "provider-context-generation"
			}
			var acceptedNative string
			got, err := p.Run(t.Context(), req, func(event domain.ProviderEvent) error {
				if event.AcceptedAt != nil {
					acceptedNative = event.NativeSessionID
				}
				return nil
			})
			if got.State != tc.state || (err != nil) != (tc.state == domain.RunUnknown) || got.Usage != nil {
				t.Fatalf("unexpected execution receipt %+v, error=%v", got, err)
			}
			if !tc.wantWindow {
				if got.ContextWindow != nil {
					t.Fatalf("unexpected context window %+v", got.ContextWindow)
				}
				return
			}
			window := got.ContextWindow
			if window == nil || window.NativeSessionID != fixtureSession || window.Model != "fixture-model" ||
				window.Generation != req.ContextGeneration || window.Basis != domain.ContextWindowSampled ||
				window.ObservedAt.IsZero() || acceptedNative != fixtureSession || got.NativeSessionID != fixtureSession {
				t.Fatalf("observation=%+v receipt native=%q accepted native=%q", window, got.NativeSessionID, acceptedNative)
			}
			pressure := contextpack.EvaluateCompaction(window, got.NativeSessionID, req.ContextGeneration, nil)
			if pressure.State != contextpack.CompactionPressureDue || pressure.UsedTokens != 12_001 || pressure.WindowTokens != 16_000 {
				t.Fatalf("unexpected pressure %+v", pressure)
			}
		})
	}
}
