package scheduler

import "agentworkspace/internal/domain"

func Active(state domain.RunState) bool {
	switch state {
	case domain.RunStarting, domain.RunRunning, domain.RunCancelRequested, domain.RunUnknown:
		return true
	default:
		return false
	}
}

func ProvenTerminal(state domain.RunState) bool {
	switch state {
	case domain.RunNotStarted, domain.RunSucceeded, domain.RunFailed, domain.RunAborted, domain.RunTruncated:
		return true
	default:
		return false
	}
}

func PendingWrite(outcome domain.OperationOutcome) bool {
	switch outcome {
	case domain.OperationPending, domain.OperationUnknown, domain.OperationSyncError:
		return true
	default:
		return false
	}
}
