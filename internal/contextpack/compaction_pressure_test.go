package contextpack

import (
	"math"
	"testing"

	"agentworkspace/internal/domain"
)

func TestEvaluateCompactionUsesCurrentWindowSample(t *testing.T) {
	some := func(v int64) *int64 { return &v }
	base := domain.ContextWindowObservation{
		NativeSessionID: "thread", Generation: "epoch", Model: "chosen", Basis: domain.ContextWindowEstimated,
		WindowTokens: 100_000, LatestTokens: some(64_999), PeakTokens: some(97_000),
	}
	for _, tc := range []struct {
		name      string
		latest    *int64
		reserve   *int64
		threshold int64
		want      CompactionPressureState
	}{
		{"peak does not trigger", some(64_999), nil, 65_000, CompactionPressureBelow},
		{"fallback reserve", some(65_000), nil, 65_000, CompactionPressureDue},
		{"explicit small reserve", some(74_999), some(1_000), 75_000, CompactionPressureBelow},
		{"explicit large reserve", some(65_000), some(40_000), 55_000, CompactionPressureDue},
		{"oversize next request", some(0), some(math.MaxInt64), 0, CompactionPressureDue},
		{"no current sample", nil, nil, 0, CompactionPressureUnavailable},
		{"invalid negative reserve", some(60_000), some(-1), 0, CompactionPressureUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := base
			obs.LatestTokens = tc.latest
			got := EvaluateCompaction(&obs, "thread", "epoch", tc.reserve)
			if got.State != tc.want || got.ThresholdTokens != tc.threshold {
				t.Fatalf("got %+v", got)
			}
		})
	}
	for _, id := range []struct{ native, epoch string }{{"other", "epoch"}, {"thread", "other"}, {"thread", ""}} {
		got := EvaluateCompaction(&base, id.native, id.epoch, nil)
		if got.State != CompactionPressureUnavailable {
			t.Fatalf("stale sample activated: %+v", got)
		}
	}
	base.WindowTokens, base.LatestTokens, base.PeakTokens = math.MaxInt64, some(math.MaxInt64), nil
	got := EvaluateCompaction(&base, "thread", "epoch", some(0))
	if got.State != CompactionPressureDue || got.ThresholdTokens != 6_917_529_027_641_081_855 {
		t.Fatalf("integer limit rounded incorrectly: %+v", got)
	}
}
