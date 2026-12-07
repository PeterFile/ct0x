package provider

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
	"agentworkspace/internal/workspacefs"
	"golang.org/x/sys/unix"
)

func probeLinuxCodexInstallation(ctx context.Context, installation linuxCodexInstallation) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "aw-codex-capability-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	home, cwd := filepath.Join(root, "home"), filepath.Join(root, "scope")
	for _, dir := range []string{home, cwd} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	launcher, err := os.Executable()
	if err != nil {
		return err
	}
	launcher, err = filepath.EvalSymlinks(launcher)
	if err != nil {
		return err
	}
	_, rootKey, _, err := workspacefs.ResolveRoot(cwd)
	if err != nil {
		return err
	}
	protected, err := workspacefs.NativeHostCredentialPaths()
	if err != nil {
		return err
	}
	spec := localsandbox.Spec{PrivateDir: home, ProtectedPaths: protected}
	installation, err = installation.stage(ctx, filepath.Join(root, "install"), protected)
	if err != nil {
		return err
	}
	data, err := installation.workerPlan(&spec, home)
	if err != nil {
		return err
	}
	request := domain.RunRequest{NativeScope: &domain.NativeExecutionScope{
		NodeID: "probe", WorkingDir: cwd, Roots: []domain.NativeExecutionRoot{
			{GrantID: "probe", Path: cwd, ResourceKey: rootKey},
		},
	}}
	if !installation.current() {
		return executableChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	worker, err := startNativeWorker(ctx, request, launcher, []string{linuxCodexModeProbeArg, string(data)}, spec,
		nil, nil, nil, func(domain.ProviderEvent) error { return nil })
	if err != nil || worker == nil {
		return stopLinuxCodexProbe(ctx, worker, errors.Join(err, linuxCodexModeUnavailable))
	}
	if err := worker.attestation.Drained(ctx); err != nil {
		return stopLinuxCodexProbe(ctx, worker, err)
	}
	if err := errors.Join(worker.cmd.Wait(), worker.attestation.Close()); err != nil {
		return err
	}
	if !installation.current() {
		return executableChanged
	}
	return ctx.Err()
}

func stopLinuxCodexProbe(ctx context.Context, worker *nativeWorker, cause error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, stopErr := worker.stop(cleanup)
	return errors.Join(cause, stopErr)
}

func runLinuxCodexModeProbe(plan linuxCodexModeWorkerPlan) error {
	if err := checkLinuxCodexModeWorker(plan); err != nil {
		return err
	}
	launcher, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return probeLinuxCodexModeHelper(ctx, launcher, plan)
}

func probeLinuxCodexModeHelper(ctx context.Context, launcher string, plan linuxCodexModeWorkerPlan) (err error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	client := os.NewFile(uintptr(fds[0]), "codex-probe-client")
	peer := os.NewFile(uintptr(fds[1]), "codex-probe-helper")
	defer peer.Close()
	conn, err := net.FileConn(client)
	_ = client.Close()
	if err != nil {
		return err
	}
	defer conn.Close()
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	defer readyRead.Close()
	defer readyWrite.Close()
	helper := linuxCodexModeHelperCommand(launcher, plan.Scratch, peer, readyWrite)
	if err := helper.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = helper.Process.Kill() })
	defer stop()
	defer func() {
		_ = conn.Close()
		if err != nil {
			_ = helper.Process.Kill()
		}
		err = errors.Join(err, helper.Wait(), ctx.Err())
	}()
	_ = readyWrite.Close()
	_ = peer.Close()
	if err := awaitLinuxCodexModeHelper(ctx, helper, readyRead, plan); err != nil {
		return err
	}
	return probeLinuxCodexHelperRPC(ctx, conn)
}
