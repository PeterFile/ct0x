package provider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/localsandbox"
)

var _ domain.RepositorySetupRunner = (*DriverRegistry)(nil)

type setupLaunch struct {
	cmd   *exec.Cmd
	input *os.File
	gate  *localsandbox.Attestation
}

const setupShell = "/bin/bash"

var setupTools = []string{
	"/bin/cat", "/bin/chmod", "/bin/cp", "/bin/mkdir", "/bin/mv", "/bin/rm", "/bin/sleep",
	"/usr/bin/basename", "/usr/bin/cut", "/usr/bin/dirname", "/usr/bin/grep", "/usr/bin/head",
	"/usr/bin/sed", "/usr/bin/sort", "/usr/bin/tail", "/usr/bin/tee", "/usr/bin/touch",
	"/usr/bin/tr", "/usr/bin/uniq", "/usr/bin/wc",
}

func setupArgs(path string) []string {
	return []string{"--noprofile", "--norc", "--posix", "-e", "-o", "pipefail", path}
}

func (r *DriverRegistry) RunRepositorySetup(ctx context.Context, setup domain.RepositorySetup, authorize domain.RepositorySetupPermit) error {
	r.mu.RLock()
	closed := r.closed
	r.mu.RUnlock()
	if closed || len(setup.Script) == 0 || setup.RootKey == "" || authorize == nil || ctx.Err() != nil {
		return domain.ErrSetupUnavailable
	}
	private, err := os.MkdirTemp(filepath.Dir(setup.Worktree), ".setup-")
	if err != nil {
		return domain.ErrSetupUnavailable
	}
	defer os.RemoveAll(private)
	home := filepath.Join(private, "home")
	if os.Mkdir(home, 0700) != nil {
		return domain.ErrSetupUnavailable
	}
	launch, err := setupCommand(setup, private, home)
	if err != nil {
		return domain.ErrSetupUnavailable
	}
	defer launch.input.Close()
	if launch.gate != nil {
		defer launch.gate.Close()
	}
	cmd := launch.cmd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	for _, file := range cmd.ExtraFiles {
		_ = file.Close()
	}
	if err != nil {
		return domain.ErrSetupUnavailable
	}
	identity, err := identify(cmd.Process.Pid)
	if err != nil || identity.PGID != identity.PID || identity.PID <= 1 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return domain.ErrSetupUnavailable
	}
	if launch.gate != nil {
		startup, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := launch.gate.Ready(startup)
		cancel()
		if err != nil || !verifyMountedSetupInput(launch.input, setup.Script) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return domain.ErrSetupUnavailable
		}
	}
	err = authorize(identity, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if launch.gate != nil {
			return launch.gate.Permit()
		}
		_, err := launch.input.Write(setup.Script[:1])
		return err
	})
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	wait := make(chan error, 1)
	go func() {
		var inputErr error
		if launch.gate == nil {
			_, inputErr = launch.input.Write(setup.Script[1:])
			_ = launch.input.Close()
		}
		wait <- errors.Join(inputErr, cmd.Wait())
	}()
	select {
	case err = <-wait:
	case <-ctx.Done():
		if launch.gate != nil {
			_ = launch.gate.Stop()
		}
		_ = syscall.Kill(-identity.PGID, syscall.SIGKILL)
		err = <-wait
	}
	if !launch.drained(identity.PGID) {
		return domain.ErrSetupUndrained
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "仓库初始化脚本执行失败，模型未启动。请核对脚本和沙箱允许的命令"}
	}
	return nil
}

func (launch setupLaunch) drained(group int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if launch.gate != nil {
		if alive, err := launch.gate.Alive(); err != nil || alive && launch.gate.Stop() != nil {
			return false
		}
		return launch.gate.Drained(ctx) == nil
	}
	for {
		if err := syscall.Kill(-group, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return true
		} else if err != nil || ctx.Err() != nil {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func verifyMountedSetupInput(input *os.File, script []byte) bool {
	if err := os.Remove(input.Name()); err != nil {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(input, int64(len(script))+1))
	if err != nil || !bytes.Equal(data, script) {
		return false
	}
	info, err := input.Stat()
	return err == nil && info.Sys().(*syscall.Stat_t).Nlink == 0
}
