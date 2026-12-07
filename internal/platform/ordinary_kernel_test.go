package platform

import (
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestOrdinaryKernelSettlementRequiresBoundTerminalIdentity(t *testing.T) {
	process := domain.ProcessIdentity{PID: 902, PGID: 902, BootID: "fixture-boot", StartedAt: "fixture-start"}
	replaced := process
	replaced.StartedAt = "different-start"
	selection := domain.ProviderSelection{ID: "fixture", Path: "/fixture/cli", Version: "1", Transport: "rpc", ExecutableIdentity: "fixture-id"}
	changed := selection
	changed.Version = "2"
	now := time.Now()
	job := run{turn: domain.Turn{ClaimToken: "claim", Process: domain.ProcessIdentity{BootID: gatedLaunchBootPrefix + process.BootID}}}
	accepted := domain.Turn{State: domain.RunRunning, Process: process, AcceptedAt: &now}
	proof := ordinaryKernelExit{process: process, absent: true}
	for _, tc := range []struct {
		name string
		edit func(*domain.Turn, *ordinaryKernelExit, *domain.ExecutionReceipt)
		want bool
	}{
		{"confirmed", func(_ *domain.Turn, _ *ordinaryKernelExit, _ *domain.ExecutionReceipt) {}, true},
		{"group still active", func(_ *domain.Turn, p *ordinaryKernelExit, _ *domain.ExecutionReceipt) { p.absent = false }, false},
		{"missing provider evidence", func(_ *domain.Turn, _ *ordinaryKernelExit, r *domain.ExecutionReceipt) { r.Provider = nil }, false},
		{"different provider", func(_ *domain.Turn, _ *ordinaryKernelExit, r *domain.ExecutionReceipt) {
			r.Provider.Selection = changed
		}, false},
		{"different terminal process", func(_ *domain.Turn, _ *ordinaryKernelExit, r *domain.ExecutionReceipt) { r.Process = replaced }, false},
		{"changed before persistence", func(t *domain.Turn, _ *ordinaryKernelExit, _ *domain.ExecutionReceipt) { t.Process = replaced }, false},
		{"unaccepted", func(t *domain.Turn, _ *ordinaryKernelExit, _ *domain.ExecutionReceipt) { t.AcceptedAt = nil }, false},
		{"cancel before group drain", func(t *domain.Turn, p *ordinaryKernelExit, r *domain.ExecutionReceipt) {
			t.State, p.absent, r.State = domain.RunCancelRequested, false, domain.RunAborted
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &Service{}
			service.providerRuns.Store("claim", &providerRunBinding{selection: selection, process: process, ordinaryKernel: true})
			receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process,
				Provider: &domain.ProviderRunEvidence{Selection: selection, Trust: domain.TrustedLocal}}
			turn, evidence := accepted, proof
			tc.edit(&turn, &evidence, &receipt)
			terminal := service.settleOrdinaryExit(job, turn, evidence, &receipt)
			gotTrust := receipt.Provider != nil && receipt.Provider.Trust == domain.OSKernelSandbox
			if terminal != tc.want || gotTrust != tc.want {
				t.Fatalf("settled=%t, kernel-trusted=%t, want both %t", terminal, gotTrust, tc.want)
			}
		})
	}
}

func TestOrdinaryKernelSettlementKeepsPrelaunchWithdrawal(t *testing.T) {
	initial := domain.ProcessIdentity{BootID: gatedLaunchBootPrefix + "fixture-boot"}
	turn := domain.Turn{State: domain.RunStarting, Process: initial}
	proof := ordinaryKernelExit{process: initial}
	r := domain.ExecutionReceipt{State: domain.RunNotStarted}
	if !ordinaryKernelTerminal(turn, proof, &r) {
		t.Fatal("the run is still behind the launch gate")
	}
	turn.Process = domain.ProcessIdentity{PID: 902, PGID: 902, BootID: "fixture-boot", StartedAt: "fixture-start"}
	proof.process = turn.Process
	if ordinaryKernelTerminal(turn, proof, &r) {
		t.Fatal("an unresolved bound process was released")
	}
	proof.absent = true
	if !ordinaryKernelTerminal(turn, proof, &r) {
		t.Fatal("a withdrawn launch is proven stopped")
	}
	r.Process = turn.Process
	r.NativeSessionID = "constructed-before-mcp"
	r.Provider = &domain.ProviderRunEvidence{Trust: domain.TrustedLocal}
	service := &Service{}
	if !service.settleOrdinaryExit(run{}, turn, proof, &r) || r.Provider.Trust != domain.TrustedLocal {
		t.Fatal("a pre-turn protocol failure should settle without claiming kernel trust")
	}
}

func TestOrdinaryKernelSettlementBindsVerifierWithoutSourceTree(t *testing.T) {
	process := domain.ProcessIdentity{PID: 902, PGID: 902, BootID: "fixture-boot", StartedAt: "fixture-start"}
	selection := domain.ProviderSelection{ID: "fixture", Path: "/fixture/cli", Version: "1", Transport: "rpc", ExecutableIdentity: "fixture-id"}
	job := run{turn: domain.Turn{ClaimToken: "claim"}, member: domain.Member{MemberInput: domain.MemberInput{ProviderID: selection.ID}},
		wakeup: domain.Wakeup{Reason: verifierPrefix + "no-source-tree"}}
	service := &Service{}
	event := domain.ProviderEvent{Process: &process, Selection: selection}
	service.bindProviderRun(job, event, false)
	if _, found := service.providerRuns.Load(job.turn.ClaimToken); found {
		t.Fatal("ordinary verifier binding changed on the legacy path")
	}
	service.bindProviderRun(job, event, true)
	now := time.Now()
	turn := domain.Turn{State: domain.RunRunning, Process: process, AcceptedAt: &now}
	receipt := domain.ExecutionReceipt{State: domain.RunSucceeded, Process: process,
		Provider: &domain.ProviderRunEvidence{Selection: selection, Trust: domain.TrustedLocal}}
	if !service.settleOrdinaryExit(job, turn, ordinaryKernelExit{process: process, absent: true}, &receipt) ||
		receipt.Provider.Trust != domain.OSKernelSandbox {
		t.Fatal("the verifier's bound ordinary sandbox could not settle")
	}
}
