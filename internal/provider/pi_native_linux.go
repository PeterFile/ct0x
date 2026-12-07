package provider

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

type piNativeTools struct {
	*piNativeBroker
	SocketPath string
	worker     *nativeWorker
	closeOnce  sync.Once
	receipt    *domain.NativeWorkerReceipt
	closeErr   error
}

func startPiNativeTools(ctx context.Context, req domain.RunRequest, brokerDir string, spec localsandbox.Spec,
	diagnostics *os.File, notify func(domain.ProviderEvent) error) (*piNativeTools, error) {
	return startPiNativeToolsWithRelay(ctx, req, brokerDir, spec, nil, diagnostics, notify)
}

func startPiNativeToolsWithRelay(ctx context.Context, req domain.RunRequest, brokerDir string, spec localsandbox.Spec,
	relay *localsandbox.PrivateLoopback, diagnostics *os.File, notify func(domain.ProviderEvent) error) (*piNativeTools, error) {
	tools, err := newPiNativeTools(brokerDir)
	if err != nil {
		return nil, err
	}
	err = tools.startWithRelay(ctx, req, spec, relay, diagnostics, notify)
	if err != nil {
		_, closeErr := tools.Close()
		return tools, errors.Join(err, closeErr)
	}
	return tools, nil
}

func newPiNativeTools(brokerDir string) (*piNativeTools, error) {
	if !filepath.IsAbs(brokerDir) {
		return nil, domain.Invalid
	}
	info, err := os.Lstat(brokerDir)
	mount, ok := fileHostOwner(info)
	resolved, resolveErr := filepath.EvalSymlinks(brokerDir)
	if err != nil || !ok || mount != uint32(os.Geteuid()) || resolved != brokerDir || resolveErr != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, domain.Invalid
	}
	tools := &piNativeTools{SocketPath: filepath.Join(brokerDir, "pi-tools.sock")}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: tools.SocketPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(tools.SocketPath, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	tools.piNativeBroker, err = newPiNativeBroker(listener, tools.requireWorker, func() {
		if tools.worker != nil {
			_ = tools.worker.attestation.Stop()
		}
	})
	if err != nil {
		return nil, err
	}
	return tools, nil
}

func (tools *piNativeTools) startWithRelay(ctx context.Context, req domain.RunRequest, spec localsandbox.Spec, relay *localsandbox.PrivateLoopback,
	diagnostics *os.File, notify func(domain.ProviderEvent) error) error {
	if req.NativeScope == nil || req.CWD != req.NativeScope.WorkingDir || notify == nil {
		return domain.Invalid
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	spec.ProtectedPaths = append(spec.ProtectedPaths, filepath.Dir(tools.SocketPath))
	tools.worker, err = startNativeWorkerWithRelay(ctx, req, binary, []string{piNativeWorkerArg}, spec, relay, tools.workerIn, tools.workerOut, diagnostics, notify)
	_ = tools.workerIn.Close()
	_ = tools.workerOut.Close()
	if err != nil {
		return err
	}
	if err := tools.RequireWorker(); err != nil {
		return err
	}
	tools.serve(ctx)
	return nil
}

func fileHostOwner(info os.FileInfo) (uint32, bool) {
	if info == nil {
		return 0, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Uid, true
}

func (tools *piNativeTools) requireWorker() error {
	if tools.worker == nil {
		return errPiNativeInterrupted
	}
	alive, err := tools.worker.attestation.Alive()
	if err != nil || !alive {
		return errPiNativeInterrupted
	}
	return nil
}

func (tools *piNativeTools) Close() (*domain.NativeWorkerReceipt, error) {
	tools.closeOnce.Do(func() {
		if tools.worker != nil && tools.worker.lease != nil && tools.RequireWorker() != nil {
			tools.fault.Store(true)
		}
		brokerErr := tools.piNativeBroker.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var err error
		tools.receipt, err = tools.worker.stop(ctx)
		if tools.fault.Load() && !errors.Is(brokerErr, errPiNativeInterrupted) {
			brokerErr = errors.Join(brokerErr, errPiNativeInterrupted)
		}
		tools.closeErr = errors.Join(brokerErr, err)
	})
	return tools.receipt, tools.closeErr
}
