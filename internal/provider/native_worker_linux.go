package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

type nativeWorker struct {
	cmd         *exec.Cmd
	attestation *localsandbox.Attestation
	lease       *domain.NativeWorkerLease
}

func startNativeWorker(ctx context.Context, request domain.RunRequest, executable string, args []string,
	spec localsandbox.Spec, in, out, diagnostics *os.File, notify func(domain.ProviderEvent) error, inherited ...*os.File) (*nativeWorker, error) {
	if request.NativeScope == nil || notify == nil {
		return nil, domain.Invalid
	}
	spec.WorkingDir = request.NativeScope.WorkingDir
	if path := request.NativeScope.GitControlFile; path != "" {
		spec.ReadOnlyFiles = append(spec.ReadOnlyFiles, path)
	}
	spec.ReadOnlyRoots = nil
	spec.WritableRoots = nil
	spec.ExpectedRootKeys = make(map[string]string, len(request.NativeScope.Roots))
	for _, root := range request.NativeScope.Roots {
		spec.ExpectedRootKeys[root.Path] = root.ResourceKey
		if root.Writable {
			spec.WritableRoots = append(spec.WritableRoots, root.Path)
		} else {
			spec.ReadOnlyRoots = append(spec.ReadOnlyRoots, root.Path)
		}
	}
	cmd, err := localsandbox.Command(executable, args, spec)
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, diagnostics
	fence, err := localsandbox.Attach(cmd)
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, inherited...)
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, fence.Close())
	}
	worker := &nativeWorker{cmd: cmd, attestation: fence}
	readyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ready, err := fence.Ready(readyCtx)
	if err != nil {
		return worker, err
	}
	start, err := identify(ready.PID)
	if err != nil {
		return worker, err
	}
	lease := domain.NativeWorkerLease{
		ScopeHash: request.NativeScope.Fingerprint(),
		Worker: domain.NativeWorkerIdentity{
			PID: ready.PID, StartedAt: start.StartedAt, BootID: start.BootID, PIDNamespace: strconv.FormatUint(ready.PIDNamespace, 10),
			NetworkNamespace: strconv.FormatUint(ready.NetworkNamespace, 10), LandlockABI: ready.LandlockABI,
		},
	}
	worker.lease = &lease
	if err := notify(domain.ProviderEvent{NativeWorker: &lease}); err != nil {
		return worker, err
	}
	return worker, fence.Permit()
}

func (worker *nativeWorker) stop(ctx context.Context) (*domain.NativeWorkerReceipt, error) {
	if worker == nil {
		return nil, nil
	}
	var waited error
	drained := false
	if worker.lease != nil {
		_ = worker.attestation.Stop()
		drained = worker.attestation.Drained(ctx) == nil
	}
	closeErr := worker.attestation.Close()
	if !drained && worker.cmd.Process != nil {
		_ = worker.cmd.Process.Kill()
	}
	if err := worker.cmd.Wait(); err != nil {
		var stopped *exec.ExitError
		if !errors.As(err, &stopped) {
			waited = err
		}
	}
	if worker.lease == nil {
		return nil, errors.Join(closeErr, waited)
	}
	if !drained {
		return &domain.NativeWorkerReceipt{Lease: *worker.lease}, errors.Join(domain.Unavailable, closeErr, waited)
	}
	return &domain.NativeWorkerReceipt{Lease: *worker.lease, Drained: true}, errors.Join(closeErr, waited)
}
