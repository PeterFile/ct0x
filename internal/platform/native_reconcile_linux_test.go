package platform_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
)

type nativeReconcileProvider struct {
	*testProvider
	workerStopped atomic.Bool
}

func (*nativeReconcileProvider) SupportsNativeExecution(id string) bool { return id == "test" }
func (*nativeReconcileProvider) LaunchBootID() (string, error)          { return process.BootID, nil }
func (*nativeReconcileProvider) GatesLaunch(id string) bool             { return id == "test" }

func (p *nativeReconcileProvider) InspectNativeWorker(_ context.Context, worker domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if worker.PID != process.PID+1 {
		return domain.ProcessMismatch, nil
	}
	if !p.workerStopped.Load() {
		return domain.ProcessMatching, nil
	}
	return domain.ProcessAbsent, nil
}

func TestNativeReconcileBindsDiskEvidenceBeforeReleasingClaims(t *testing.T) {
	root := t.TempDir()
	f := newFixtureWithRouter(t, testMessageRouter(fixtureDiscussion), root)
	adapter := &nativeReconcileProvider{testProvider: f.p}
	config := f.serviceConfig
	config.DataDir, config.MaxActive = t.TempDir(), 1
	service, err := platform.New(config, f.db, adapter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.s = service
	target := filepath.Join(root, "report.txt")
	if err := os.WriteFile(target, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	member := f.member(t, "原生编码", domain.Permanent)
	f.authorizeWrite(t, member, root)
	accepted := make(chan domain.ExecutionIdentity, 1)
	f.p.run = func(ctx context.Context, req domain.RunRequest, events func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
		receipt := domain.ExecutionReceipt{State: domain.RunNotStarted, Process: process}
		if err := events(domain.ProviderEvent{Process: &process}); err != nil {
			return receipt, err
		}
		if req.NativeScope == nil {
			return receipt, nil
		}
		lease := domain.NativeWorkerLease{ScopeHash: req.NativeScope.Fingerprint(),
			Worker: domain.NativeWorkerIdentity{PID: process.PID + 1, BootID: process.BootID, StartedAt: "test-worker",
				PIDNamespace: "1234", NetworkNamespace: "5678", LandlockABI: 8}}
		if err := events(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
			return receipt, err
		}
		id, err := f.s.AuthenticateMember(ctx, req.MCPToken)
		if err != nil {
			return receipt, err
		}
		if err := os.WriteFile(filepath.Join(req.CWD, "report.txt"), []byte("after"), 0600); err != nil {
			return receipt, err
		}
		at := time.Now().UTC()
		accepted <- id
		receipt.State, receipt.AcceptedAt = domain.RunSucceeded, &at
		receipt.NativeWorker = &domain.NativeWorkerReceipt{Lease: lease}
		return receipt, nil
	}
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var id domain.ExecutionIdentity
	select {
	case id = <-accepted:
	case <-time.After(4 * time.Second):
		t.Fatal("native attempt missing")
	}
	waitFor(t, func() bool {
		run, err := f.s.AgentRun(f.ctx, id.TurnID)
		return err == nil && run.State == domain.RunUnknown
	})
	claims := func() int {
		t.Helper()
		var count int
		if err := f.db.View(f.ctx, func(r domain.Reader) error {
			current, err := r.Claims(id.TurnID)
			count = len(current)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if count := claims(); count != 1 {
		t.Fatalf("unconfirmed worker has %d retained claims", count)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	in := domain.ReconcileInput{Process: process, Mode: domain.ReconcileNoWriteOps}
	if _, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("native worker still running")); !errors.Is(err, domain.PreconditionFailed) {
		t.Fatalf("live worker reconciliation: %v", err)
	}
	adapter.workerStopped.Store(true)
	if _, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("native file observations")); !errors.Is(err, domain.PreconditionRequired) {
		t.Fatalf("native changes reconciliation: %v", err)
	}
	_, err = f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("native file observations"))
	var review domain.Problem
	if !errors.As(err, &review) || review.NativeReview == nil || len(review.NativeReview.Revision) != 64 || review.NativeReview.Count != 1 {
		t.Fatalf("native review: %+v, %v", review, err)
	}
	in.Mode, in.NativeRevision = domain.ReconcileConfirmedWrite, review.NativeReview.Revision
	if err := os.WriteFile(target, []byte("updated while reviewing"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("native stale review"))
	if !errors.As(err, &review) || review.Code != domain.PreconditionRequired || review.NativeReview == nil ||
		review.NativeReview.Revision == in.NativeRevision || claims() != 1 {
		t.Fatalf("stale review: %+v, %v", review, err)
	}
	in.NativeRevision = review.NativeReview.Revision
	result, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("native confirmed"))
	if err != nil || result.Attempt.State != domain.RunFailedReconciled || claims() != 0 {
		t.Fatalf("complete reconciliation: %+v, %v", result, err)
	}
	replay, err := f.s.ReconcileAttempt(f.ctx, id.ProjectID, id.AttemptID, in, key("native confirmed"))
	if err != nil || replay.AuditID != result.AuditID {
		t.Fatalf("replay: %+v, %v", replay, err)
	}
}
