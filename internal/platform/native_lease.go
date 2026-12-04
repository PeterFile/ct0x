package platform

import (
	"encoding/json"
	"errors"

	"agentworkspace/internal/domain"
)

func armNativeWorker(tx domain.Transaction, job run, planned *domain.NativeExecutionScope, lease domain.NativeWorkerLease, baseline domain.NativeInventoryReference, verifier *preparedPinnedVerification) error {
	if planned == nil || lease.Worker.PID <= 1 || lease.Worker.BootID == "" || lease.Worker.StartedAt == "" ||
		lease.Worker.PIDNamespace == "" || lease.Worker.NetworkNamespace == "" || lease.Worker.LandlockABI < 4 {
		return domain.PreconditionFailed
	}
	var current *domain.NativeExecutionScope
	var err error
	if verifier != nil {
		current, _, err = revalidatePinnedVerifier(tx, job, *verifier)
	} else {
		current, err = currentNativeExecutionScope(tx, job)
	}
	if err != nil {
		return err
	}
	if current == nil || current.Fingerprint() != planned.Fingerprint() || lease.ScopeHash != current.Fingerprint() {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "执行端的目录授权或物理身份已变化"}
	}
	writable := len(nativeInventoryRoots(*current)) != 0
	if writable != (len(baseline.SHA256) == 64 && baseline.Size > 0) {
		return domain.PreconditionFailed
	}
	record := domain.NativeWorkerRecord{Lease: lease, Scope: *current, Baseline: baseline}
	previous, err := tx.NativeWorkerRecord(job.turn.Scope, job.turn.ID)
	if err == nil {
		if previous.Lease == lease && previous.Scope.Fingerprint() == lease.ScopeHash && previous.Baseline == baseline {
			return nil
		}
		return domain.Conflict
	}
	if !errors.Is(err, domain.NotFound) {
		return err
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: job.turn.Scope, ActorID: domain.Platform,
		Type: "native_worker_armed", EntityType: "turn", EntityID: job.turn.ID, Payload: payload, CreatedAt: now()})
}

func nativeTerminal(r domain.Reader, turn domain.Turn, scope *domain.NativeExecutionScope, receipt *domain.ExecutionReceipt) (bool, error) {
	if scope == nil {
		return true, nil
	}
	record, err := r.NativeWorkerRecord(turn.Scope, turn.ID)
	if errors.Is(err, domain.NotFound) {
		return receipt.State == domain.RunNotStarted, nil
	}
	if err != nil {
		return false, err
	}
	if receipt.NativeWorker == nil || !receipt.NativeWorker.Drained || receipt.NativeWorker.Lease != record.Lease {
		receipt.Reason = "执行端未取得内核停止回执，保留写入锁等待对账"
		return false, nil
	}
	if receipt.Provider != nil {
		receipt.Provider.Trust = domain.OSKernelSandbox
	}
	return true, nil
}
