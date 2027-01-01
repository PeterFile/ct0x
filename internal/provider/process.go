package provider

import (
	"os"
	"syscall"
	"time"

	"agentworkspace/internal/domain"
)

func signalIdentity(id domain.ProcessIdentity) error {
	return sendProcessSignal(id, syscall.SIGTERM)
}

type parkState uint8

const (
	parkDenied parkState = iota
	parkPending
	parkReady
)

func parkProcess(id domain.ProcessIdentity) bool {
	if id.PID <= 1 || id.PID != id.PGID || id.PID == os.Getpid() || sendProcessSignal(id, syscall.SIGSTOP) != nil {
		return false
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	for {
		state := stoppedAlone(id.PID)
		if state == parkReady {
			current, err := identify(id.PID)
			return err == nil && current == id
		}
		if state == parkDenied || time.Now().After(deadline) {
			_ = sendProcessSignal(id, syscall.SIGCONT)
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

func processParked(id domain.ProcessIdentity) bool {
	if id.PID <= 1 || id.PID != id.PGID || stoppedAlone(id.PID) != parkReady {
		return false
	}
	current, err := identify(id.PID)
	return err == nil && current == id
}

func resumeProcess(id domain.ProcessIdentity) bool {
	return processParked(id) && sendProcessSignal(id, syscall.SIGCONT) == nil
}
