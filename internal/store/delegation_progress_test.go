package store

import (
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestReportedDelegationStillShowsUnresolvedExecution(t *testing.T) {
	d := domain.WorkDelegation{
		Status: "reported", ReportID: "report", ExecutionState: domain.RunUnknown,
		ExecutionReason: "需要核对 token=example-secret",
	}
	deriveDelegationState(&d, false)
	if d.State != "awaiting_reconciliation" || !d.NeedsAttention || d.ReportID != "report" {
		t.Errorf("unknown execution hidden behind report: %+v", d)
	}
	if strings.Contains(d.ExecutionReason+d.AttentionReason, "example-secret") {
		t.Error("credential leaked in progress")
	}
}

func TestReportedDelegationRetainsExecutionFailure(t *testing.T) {
	for _, state := range []domain.RunState{domain.RunFailed, domain.RunAborted, domain.RunTruncated, domain.RunFailedReconciled, domain.RunAbortedAfterCrash} {
		t.Run(string(state), func(t *testing.T) {
			d := domain.WorkDelegation{Status: "reported", ReportID: "report", ExecutionState: state, ExecutionReason: "交回后执行中断"}
			deriveDelegationState(&d, false)
			if d.State != "failed" || !d.NeedsAttention || d.AttentionReason != d.ExecutionReason || d.ReportID != "report" || d.ExecutionState != state {
				t.Fatalf("report hid execution failure: %+v", d)
			}
		})
	}
}
