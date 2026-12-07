package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

func linuxWorkerInPrivateSandbox() bool {
	noNewPrivs, nnpErr := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if nnpErr != nil || noNewPrivs != 1 {
		return false
	}
	ppid := os.Getppid()
	if ppid == 1 {
		return true
	}
	if ppid <= 1 {
		return false
	}
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", ppid))
	if err != nil {
		return false
	}
	return strings.HasPrefix(string(cmdline), "/.agent-workspace/jail\x00agent-workspace-linux-jail\x00")
}

type nativeWorker struct {
	cmd         *exec.Cmd
	attestation *localsandbox.Attestation
	lease       *domain.NativeWorkerLease
	gitView     *workspacefs.NativeWorktreeGitView
}

func startNativeWorker(ctx context.Context, request domain.RunRequest, executable string, args []string,
	spec localsandbox.Spec, in, out, diagnostics *os.File, notify func(domain.ProviderEvent) error, inherited ...*os.File) (*nativeWorker, error) {
	return startNativeWorkerWithRelay(ctx, request, executable, args, spec, nil, in, out, diagnostics, notify, inherited...)
}

func startNativeWorkerWithRelay(ctx context.Context, request domain.RunRequest, executable string, args []string,
	spec localsandbox.Spec, relay *localsandbox.PrivateLoopback, in, out, diagnostics *os.File, notify func(domain.ProviderEvent) error, inherited ...*os.File) (worker *nativeWorker, err error) {
	if request.NativeScope == nil || notify == nil {
		return nil, domain.Invalid
	}
	spec.WorkingDir = request.NativeScope.WorkingDir
	var gitView *workspacefs.NativeWorktreeGitView
	defer func() {
		if gitView != nil && worker == nil {
			err = errors.Join(err, gitView.Close())
		}
	}()
	if binding := request.NativeScope.WorktreeGit; binding != nil || request.NativeScope.GitControlFile != "" {
		if binding == nil || request.NativeScope.GitControlFile != filepath.Join(spec.WorkingDir, ".git") {
			return nil, domain.PreconditionFailed
		}
		gitView, err = workspacefs.PrepareNativeWorktreeGit(ctx, binding.SourceRoot, spec.WorkingDir, binding.BaseCommit, filepath.Dir(spec.PrivateDir))
		if err != nil {
			return nil, err
		}
		spec.WorktreeGit = &localsandbox.WorktreeGitView{Directory: gitView.Directory, Marker: gitView.Marker, CommonDir: gitView.CommonDir, Git: gitView.Git}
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
	var cmd *exec.Cmd
	if relay != nil {
		configured := *relay
		configured.InheritedFDs = len(inherited)
		cmd, err = localsandbox.CommandWithPrivateLoopback(executable, args, spec, configured)
	} else {
		cmd, err = localsandbox.Command(executable, args, spec)
	}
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
	worker = &nativeWorker{cmd: cmd, attestation: fence, gitView: gitView}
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
	if worker.gitView != nil && (drained || worker.lease == nil) {
		closeErr = errors.Join(closeErr, worker.gitView.Close())
		worker.gitView = nil
	}
	if worker.lease == nil {
		return nil, errors.Join(closeErr, waited)
	}
	if !drained {
		return &domain.NativeWorkerReceipt{Lease: *worker.lease}, errors.Join(domain.Unavailable, closeErr, waited)
	}
	return &domain.NativeWorkerReceipt{Lease: *worker.lease, Drained: true}, errors.Join(closeErr, waited)
}
