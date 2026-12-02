package provider

import (
	"agentworkspace/internal/domain"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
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

func signalIdentity(id domain.ProcessIdentity) error {
	live, err := identify(id.PID)
	if err != nil {
		return err
	}
	if live != id {
		return domain.PreconditionFailed
	}
	return unix.Kill(id.PID, unix.SIGTERM)
}
