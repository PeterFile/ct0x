package provider

import (
	"agentworkspace/internal/domain"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"strconv"
	"strings"
)

func bootIdentity() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data)), err
}

func processStart(pid int) (string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	stat := string(data)
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return "", fmt.Errorf("无法识别进程启动时间")
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) <= 19 {
		return "", fmt.Errorf("无法识别进程启动时间")
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return "", err
	}
	return fields[19], nil
}

func signalIdentity(id domain.ProcessIdentity) error {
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
	return unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
}
