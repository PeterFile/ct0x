package contextpack

import "agentworkspace/internal/domain"

type CompactionPressureState string

const (
	CompactionPressureUnavailable CompactionPressureState = "unavailable"
	CompactionPressureBelow       CompactionPressureState = "below_threshold"
	CompactionPressureDue         CompactionPressureState = "due"
)

type CompactionPressure struct {
	State           CompactionPressureState
	UsedTokens      int64
	WindowTokens    int64
	ReserveTokens   int64
	ThresholdTokens int64
}

func EvaluateCompaction(observation *domain.ContextWindowObservation, nativeID, generation string, reserve *int64) CompactionPressure {
	out := CompactionPressure{State: CompactionPressureUnavailable}
	if observation == nil || nativeID == "" || generation == "" || observation.NativeSessionID != nativeID ||
		observation.Generation != generation || observation.Model == "" || observation.WindowTokens <= 0 ||
		observation.LatestTokens == nil || *observation.LatestTokens < 0 ||
		(observation.PeakTokens != nil && *observation.PeakTokens < *observation.LatestTokens) {
		return out
	}
	if observation.Basis != domain.ContextWindowSampled && observation.Basis != domain.ContextWindowEstimated {
		return out
	}
	window := observation.WindowTokens
	next := windowPercent(window, 30)
	if reserve != nil {
		if *reserve < 0 {
			return out
		}
		next = *reserve
	}
	threshold := min(windowPercent(window, 75), max(0, windowPercent(window, 95)-next))
	out = CompactionPressure{
		State: CompactionPressureBelow, UsedTokens: *observation.LatestTokens, WindowTokens: window,
		ReserveTokens: next, ThresholdTokens: threshold,
	}
	if out.UsedTokens >= out.ThresholdTokens {
		out.State = CompactionPressureDue
	}
	return out
}

func windowPercent(window, percent int64) int64 {
	return window/100*percent + window%100*percent/100
}
