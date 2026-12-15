package provider

import (
	"context"
	"errors"
	"os"

	"agentworkspace/internal/domain"

	"golang.org/x/sys/unix"
)

func (*Provider) SupportsNativeExecution(id string) bool {
	return id == "pi"
}

func linuxCodexKernelReadiness() *domain.NativeExecutionReadiness {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return &domain.NativeExecutionReadiness{Reason: "未找到 Linux 内核执行所需的 bubblewrap"}
	}
	abi, _, err := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if err != 0 || abi < 4 {
		return &domain.NativeExecutionReadiness{Reason: "Linux 内核执行需要 Landlock ABI 4 或更新版本"}
	}
	return &domain.NativeExecutionReadiness{Ready: true}
}

func (*Provider) InspectNativeWorker(ctx context.Context, want domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if want.PID <= 1 || want.BootID == "" || want.StartedAt == "" || want.PIDNamespace == "" ||
		want.NetworkNamespace == "" || want.LandlockABI < 4 {
		return domain.ProcessMismatch, nil
	}
	boot, err := bootIdentity()
	if err != nil {
		return "", err
	}
	if boot != want.BootID {
		return domain.ProcessAbsent, nil
	}
	pidfd, err := unix.PidfdOpen(want.PID, 0)
	if errors.Is(err, unix.ESRCH) {
		return domain.ProcessAbsent, nil
	}
	if err != nil {
		return "", err
	}
	defer unix.Close(pidfd)
	start, err := processStart(want.PID)
	if err == nil && start != want.StartedAt {
		return domain.ProcessAbsent, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, unix.ESRCH) {
		return "", err
	}
	fds := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
	count, err := unix.Poll(fds, 0)
	if err != nil {
		return "", err
	}
	if count > 0 && fds[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0 && fds[0].Revents&(unix.POLLNVAL|unix.POLLERR) == 0 {
		return domain.ProcessAbsent, nil
	}
	if count != 0 || start != want.StartedAt {
		return domain.ProcessMismatch, nil
	}
	return domain.ProcessMatching, nil
}
