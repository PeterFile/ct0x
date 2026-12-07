package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

const piNativeWorkerArg = "agent-workspace-pi-native-worker"

func init() {
	if len(os.Args) != 2 || os.Args[1] != piNativeWorkerArg {
		return
	}
	if err := runPiNativeWorker(os.Stdin, os.Stdout); err != nil {
		os.Exit(125)
	}
	os.Exit(0)
}

func (run *darwinPiRun) command() *exec.Cmd { return run.controller }

func (run *darwinPiRun) bindControl(identity domain.ProcessIdentity) { run.controlID = identity }

func (run *darwinPiRun) start(ctx context.Context, notify func(domain.ProviderEvent) error) error {
	if notify == nil || run.controlID.PID <= 1 || run.controlID.PID != run.controlID.PGID ||
		run.controlID.StartedAt == "" || run.controlID.BootID == "" {
		return domain.PreconditionFailed
	}
	switch {
	case run.request.DarwinVerification != nil:
		if err := verifyDarwinPinnedRequest(run.request, run.scratch, "pi"); err != nil {
			return err
		}
	case run.request.WorktreeVolume != nil:
		if err := verifyDarwinVolumeRequest(run.request, "pi"); err != nil {
			return err
		}
	default:
		if err := verifyDarwinNativeScopeRequest(run.request, run.scratch, "pi"); err != nil {
			return err
		}
	}
	run.worker.Stdin, run.worker.Stdout = run.broker.workerIn, run.broker.workerOut
	run.worker.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	gate, permit, err := prepareLaunchGate(run.worker)
	if err != nil {
		return err
	}
	defer permit.Close()
	startErr := run.worker.Start()
	_ = gate.Close()
	_ = run.broker.workerIn.Close()
	_ = run.broker.workerOut.Close()
	if startErr != nil {
		return startErr
	}
	run.workerDone = make(chan struct{})
	go func() {
		run.workerErr = run.worker.Wait()
		close(run.workerDone)
	}()
	worker, err := identify(run.worker.Process.Pid)
	if err != nil || worker.PID <= 1 || worker.PID != worker.PGID || worker.PID == run.controlID.PID ||
		worker.StartedAt == "" || worker.BootID != run.controlID.BootID {
		return protocolError
	}
	run.workerID = worker
	if err := run.armWorker(notify); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run.permitTried = true
	n, err := permit.Write([]byte{1})
	if n != 1 || err != nil {
		return errors.Join(protocolError, err)
	}
	run.broker.serve(ctx)
	return run.requireWorker()
}

func (run *darwinPiRun) armWorker(notify func(domain.ProviderEvent) error) error {
	hash := run.request.NativeScope.Fingerprint()
	if target := run.request.DarwinVerification; target != nil {
		path, key, info, err := workspacefs.ResolveRoot(run.scratch)
		if err != nil || path != run.scratch || info.Mode().Perm()&0077 != 0 {
			return errors.Join(domain.PreconditionFailed, err)
		}
		run.verification = &domain.DarwinVerificationLease{Target: *target, ScopeHash: hash,
			Control: run.controlID, Worker: run.workerID, ScratchDir: path, ScratchKey: key}
		if err := notify(domain.ProviderEvent{DarwinVerification: run.verification}); err != nil {
			return err
		}
		run.broker.verification = &piNativeVerification{cwd: run.request.CWD, notify: notify}
		return nil
	}
	if run.request.WorktreeVolume != nil {
		run.lease = &domain.WorktreeVolumeLease{Generation: run.request.WorktreeVolume.Generation,
			ScopeHash: hash, Control: run.controlID, Worker: run.workerID}
		return notify(domain.ProviderEvent{WorktreeVolumeLease: run.lease})
	}
	lease := domain.NativeWorkerLease{
		ScopeHash: hash,
		Worker: domain.NativeWorkerIdentity{
			PID: run.workerID.PID, PGID: run.workerID.PGID,
			StartedAt: run.workerID.StartedAt, BootID: run.workerID.BootID,
			Sandbox: "darwin-seatbelt",
		},
	}
	if err := notify(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
		return err
	}
	run.nativeLease = &lease
	return nil
}

func (run *darwinPiRun) inspectWorker() error {
	if run.workerDone == nil {
		return errPiNativeInterrupted
	}
	select {
	case <-run.workerDone:
		return errPiNativeInterrupted
	default:
	}
	observed, err := identify(run.workerID.PID)
	if err != nil || observed != run.workerID {
		return errPiNativeInterrupted
	}
	return nil
}

func (run *darwinPiRun) signalWorker() {
	if run.workerID.PID <= 1 {
		return
	}
	if observed, err := identify(run.workerID.PID); err == nil && observed == run.workerID {
		_ = syscall.Kill(-observed.PGID, syscall.SIGKILL)
	}
}

func (run *darwinPiRun) requireWorker() error { return run.broker.RequireWorker() }

func (run *darwinPiRun) activate(w *wire) error {
	return activatePiNativeTools(w, run.extension, run.bindingDir, run.activationHash, run.requireWorker)
}

func (run *darwinPiRun) allowModelDestination(dest string) {
	if run.modelTarget != nil {
		run.modelTarget.allow(dest)
	}
}

func (run *darwinPiRun) oauthDenied() bool { return run.egress != nil && run.egress.oauthBlock.Load() }

func (run *darwinPiRun) close() (*domain.NativeWorkerReceipt, error) {
	run.closeOnce.Do(func() {
		if run.publicEgress != nil {
			run.publicEgress.quiesce()
		}
		if run.broker != nil {
			run.closeErr = run.broker.Close()
		}
		run.workerAbsent = run.workerDone == nil
		if run.workerDone != nil {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-run.workerDone:
				run.workerAbsent = run.workerID.PGID > 1 && errors.Is(syscall.Kill(-run.workerID.PGID, 0), syscall.ESRCH)
				var exit *exec.ExitError
				if run.workerErr != nil && !errors.As(run.workerErr, &exit) {
					run.closeErr = errors.Join(run.closeErr, run.workerErr)
				}
			case <-timer.C:
			}
			if !run.workerAbsent {
				run.closeErr = errors.Join(run.closeErr, errPiNativeInterrupted)
			}
		}
		if run.broker != nil && run.broker.fault.Load() && !errors.Is(run.closeErr, errPiNativeInterrupted) {
			run.closeErr = errors.Join(run.closeErr, errPiNativeInterrupted)
		}
		if run.publicEgress != nil && run.workerAbsent {
			run.closeErr = errors.Join(run.closeErr, run.publicEgress.Close())
		}
		if run.mcp != nil {
			run.closeErr = errors.Join(run.closeErr, run.mcp.Close())
		}
		if run.egress != nil {
			run.closeErr = errors.Join(run.closeErr, run.egress.Close())
		}
		if run.closeHome != nil {
			run.closeHome()
		}
	})
	if run.nativeLease != nil {
		return &domain.NativeWorkerReceipt{Lease: *run.nativeLease, Drained: run.workerAbsent && run.closeErr == nil}, run.closeErr
	}
	return nil, run.closeErr
}

func (run *darwinPiRun) volumeWorkerStopped() bool { return run.workerAbsent }

func (run *darwinPiRun) volumeLease() *domain.WorktreeVolumeLease { return run.lease }

func (run *darwinPiRun) verificationLease() *domain.DarwinVerificationLease { return run.verification }

func (run *darwinPiRun) verificationStopped(ctx context.Context) (*domain.DarwinVerificationReceipt, bool) {
	if run.closeErr != nil || !run.workerAbsent || run.verification == nil {
		return nil, false
	}
	state, err := (&Provider{}).InspectDarwinVerification(ctx, *run.verification)
	if err != nil || state != domain.ProcessAbsent {
		return nil, false
	}
	return &domain.DarwinVerificationReceipt{Lease: *run.verification}, true
}

func (run *darwinPiRun) volumeLaunchStopped(ctx context.Context) *domain.WorktreeVolumeLaunchStopped {
	if run.permitTried || !run.workerAbsent {
		return nil
	}
	return inspectDarwinVolumeLaunchStopped(ctx, run.request, run.controlID, run.worker, run.workerID, run.workerDone)
}
