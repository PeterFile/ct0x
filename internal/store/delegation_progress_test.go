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
