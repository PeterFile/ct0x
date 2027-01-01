package platform

import (
	"context"
	"strings"

	"agentworkspace/internal/domain"
)

type ordinaryKernelExit struct {
	process domain.ProcessIdentity
	absent  bool
	discard func()
}

func (s *Service) checkOrdinaryProcess(ctx context.Context, job run, e domain.ProviderEvent) error {
	return checkLaunchProcess(ctx, job.node, job.route.ProviderID, job.turn.Process.BootID, e)
}

func checkLaunchProcess(ctx context.Context, node *executionNode, providerID, launch string, e domain.ProviderEvent) error {
	boot, gated := strings.CutPrefix(launch, gatedLaunchBootPrefix)
	process := *e.Process
	if !gated || boot == "" || process.BootID != boot || process.PID <= 1 || process.PGID != process.PID ||
		process.StartedAt == "" || !e.Selection.Bound() || e.Selection.ID != providerID {
		return domain.PreconditionFailed
	}
	state, err := node.Transport.Inspect(ctx, providerID, process)
	if err != nil {
		return err
	}
	if state != domain.ProcessMatching {
		return domain.PreconditionFailed
	}
	return nil
}

func (s *Service) observeOrdinaryExit(ctx context.Context, job run) (ordinaryKernelExit, error) {
	t, err := view(ctx, s, func(r domain.Reader) (domain.Turn, error) { return r.Turn(job.turn.ID) })
	if err != nil {
		return ordinaryKernelExit{}, err
	}
	if t.ClaimToken != job.turn.ClaimToken {
		return ordinaryKernelExit{}, domain.PreconditionFailed
	}
	proof := ordinaryKernelExit{process: t.Process}
	if t.Process.PID > 1 {
		state, err := job.node.Transport.Inspect(ctx, job.route.ProviderID, t.Process)
		proof.absent = err == nil && state == domain.ProcessAbsent
	}
	return proof, nil
}

func (s *Service) settleOrdinaryExit(job run, turn domain.Turn, proof ordinaryKernelExit, receipt *domain.ExecutionReceipt) bool {
	if ordinaryKernelTerminal(turn, proof, receipt) {
		if receipt.State == domain.RunNotStarted && turn.AcceptedAt == nil {
			return true
		}
		if receipt.Provider == nil && receipt.State != domain.RunSucceeded {
			return true
		}
		if bound, found := s.providerRuns.Load(job.turn.ClaimToken); found && receipt.Provider != nil && turn.AcceptedAt != nil {
			binding := bound.(*providerRunBinding)
			if binding.ordinaryKernel && receipt.Process == binding.process && receipt.Provider.Selection == binding.selection {
				receipt.Provider.Trust = domain.OSKernelSandbox
				return true
			}
		}
	}
	receipt.Reason = "普通会话未取得匹配的内核停止回执，需对账"
	return false
}

func ordinaryKernelTerminal(turn domain.Turn, proof ordinaryKernelExit, receipt *domain.ExecutionReceipt) bool {
	if turn.Process != proof.process {
		return false
	}
	if receipt.State == domain.RunNotStarted && turn.AcceptedAt == nil && receipt.Process == (domain.ProcessIdentity{}) {
		return stoppedBeforeLaunch(turn) || proof.absent
	}
	return proof.absent && receipt.Process == turn.Process
}
