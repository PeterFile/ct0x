package provider

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

func bootIdentity() (string, error) {
	return unix.Sysctl("kern.bootsessionuuid")
}

func processStart(pid int) (string, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	if p.Proc.P_pid != int32(pid) {
		return "", os.ErrNotExist
	}
	t := p.Proc.P_starttime
	return strconv.FormatInt(t.Sec, 10) + "." + strconv.FormatInt(int64(t.Usec), 10), nil
}

func installParentGuard(*exec.Cmd) {}

func stoppedAlone(pid int) parkState {
	const stopped = 4
	const traced = 0x800
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return parkDenied
	}
	state := parkDenied
	for _, p := range all {
		if int(p.Proc.P_pid) == pid {
			if int(p.Eproc.Ppid) != os.Getpid() || p.Proc.P_flag&traced != 0 {
				return parkDenied
			}
			state = parkPending
			if p.Proc.P_stat == stopped {
				state = parkReady
			}
		} else if int(p.Eproc.Ppid) == pid || int(p.Eproc.Pgid) == pid {
			return parkDenied
		}
	}
	return state
}

func sendProcessSignal(id domain.ProcessIdentity, sig syscall.Signal) error {
	live, err := identify(id.PID)
	if err != nil {
		return err
	}
	if live != id {
		return domain.PreconditionFailed
	}
	if sig != syscall.SIGTERM {
		p, err := unix.SysctlKinfoProc("kern.proc.pid", id.PID)
		if err != nil || int(p.Eproc.Ppid) != os.Getpid() {
			return domain.PreconditionFailed
		}
	}
	return unix.Kill(id.PID, sig)
}
