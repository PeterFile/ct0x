package provider

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"agentworkspace/internal/domain"
)

func bootIdentity() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data)), err
}

func processStat(dir string) ([]string, error) {
	data, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return nil, err
	}
	stat := string(data)
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return nil, fmt.Errorf("无法识别进程启动时间")
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) <= 19 {
		return nil, fmt.Errorf("无法识别进程启动时间")
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return nil, err
	}
	return fields, nil
}

func processStart(pid int) (string, error) {
	fields, err := processStat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return "", err
	}
	return fields[19], nil
}

func installParentGuard(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

func stoppedAlone(pid int) parkState {
	root := "/proc/" + strconv.Itoa(pid) + "/task/"
	tasks, err := os.ReadDir(root)
	if err != nil || len(tasks) == 0 {
		return parkDenied
	}
	for _, task := range tasks {
		dir := root + task.Name()
		fields, err := processStat(dir)
		if err != nil || fields[0] != "T" {
			return parkPending
		}
		children, err := os.ReadFile(dir + "/children")
		if err != nil || len(children) != 0 {
			return parkDenied
		}
	}
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return parkDenied
	}
	for _, process := range processes {
		other, err := strconv.Atoi(process.Name())
		if err != nil || other == pid {
			continue
		}
		pgid, err := syscall.Getpgid(other)
		if pgid == pid || err != nil && err != syscall.ESRCH {
			return parkDenied
		}
	}
	return parkReady
}

func sendProcessSignal(id domain.ProcessIdentity, sig syscall.Signal) error {
	fd, err := unix.PidfdOpen(id.PID, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	live, err := identify(id.PID)
	if err != nil {
		return err
	}
	if live != id {
		return domain.PreconditionFailed
	}
	return unix.PidfdSendSignal(fd, sig, nil, 0)
}
