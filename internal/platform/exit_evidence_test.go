package platform

import (
	"testing"

	"agentworkspace/internal/domain"
)

func TestExitWriteEvidence(t *testing.T) {
	at := now()
	process := domain.ProcessIdentity{PID: 2026, PGID: 2026, StartedAt: "start", BootID: "boot"}
	for _, tc := range []struct {
		name   string
		change func(*domain.Turn)
		safe   bool
	}{
		{"never_dispatched", func(t *domain.Turn) { t.Receipt.WriteEvidence = domain.WriteInputNotSent }, true},
		{"accepted_before_crash", func(t *domain.Turn) { t.Receipt.WriteEvidence = domain.WriteInputNotSent; t.AcceptedAt = &at }, false},
		{"no_writes", func(t *domain.Turn) {
			t.Receipt.WriteEvidence = domain.WriteNoneConfirmed
			t.Receipt.Tools = []domain.LiveToolActivity{{Kind: domain.LiveRead, State: domain.LiveToolSucceeded}}
		}, true},
		{"unverified_network", func(t *domain.Turn) {
			t.Receipt.WriteEvidence = domain.WriteNoneConfirmed
			t.Receipt.Tools = []domain.LiveToolActivity{{Kind: domain.LiveConnector}}
		}, false},
		{"shell_command", func(t *domain.Turn) {
			t.Receipt.WriteEvidence = domain.WriteNoneConfirmed
			t.Receipt.Tools = []domain.LiveToolActivity{{Kind: domain.LiveCommand}}
		}, false},
		{"cropped", func(t *domain.Turn) {
			t.Receipt.WriteEvidence = domain.WriteNoneConfirmed
			t.Receipt.ToolsCropped = true
		}, false},
		{"mismatch", func(t *domain.Turn) { t.Receipt.WriteEvidence = domain.WriteNoneConfirmed; t.Receipt.Process.PID++ }, false},
		{"sandbox_is_not_proof", func(t *domain.Turn) { t.Receipt.Provider = &domain.ProviderRunEvidence{Trust: domain.OSKernelSandbox} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turn := domain.Turn{State: domain.RunUnknown, Process: process, Receipt: &domain.ExecutionReceipt{State: domain.RunUnknown, Process: process}}
			tc.change(&turn)
			if noUnverifiedWrites(turn) != tc.safe {
				t.Fatalf("对账条件应为 %t", tc.safe)
			}
		})
	}
}
