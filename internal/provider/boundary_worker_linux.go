package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

func boundaryWorkerGate(index int, policy linuxBoundaryPolicy) *workerGate {
	return &workerGate{
		attach: func(cmd *exec.Cmd) (*os.File, *os.File, error) {
			policy.GateFD = 3 + len(cmd.ExtraFiles)
			encoded, err := json.Marshal(policy)
			if err != nil {
				return nil, nil, err
			}
			fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				return nil, nil, err
			}
			if err := unix.SetsockoptInt(fds[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
				unix.Close(fds[0])
				unix.Close(fds[1])
				return nil, nil, err
			}
			child := os.NewFile(uintptr(fds[1]), "boundary-worker")
			cmd.ExtraFiles = append(cmd.ExtraFiles, child)
			cmd.Args[index] = string(encoded)
			return child, os.NewFile(uintptr(fds[0]), "boundary-permit"), nil
		},
		pid: boundaryWorkerPID,
	}
}

func allowBoundaryWorker(fd int) bool {
	if fd < 3 || unix.Setpgid(0, 0) != nil {
		return false
	}
	defer unix.Close(fd)
	if n, err := unix.Write(fd, []byte{1}); err != nil || n != 1 {
		return false
	}
	var permit [1]byte
	n, err := unix.Read(fd, permit[:])
	return err == nil && n == 1 && permit[0] == 1
}

func boundaryWorkerPID(ctx context.Context, control *os.File) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	fd := int(control.Fd())
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for ctx.Err() == nil {
		n, err := unix.Poll(poll, 50)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			continue
		}
		var b [1]byte
		oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred))
		n, cn, flags, _, err := unix.Recvmsg(fd, b[:], oob, unix.MSG_DONTWAIT)
		if err != nil || n != 1 || b[0] != 1 || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
			return 0, protocolError
		}
		messages, err := unix.ParseSocketControlMessage(oob[:cn])
		if err != nil || len(messages) != 1 {
			return 0, protocolError
		}
		cred, err := unix.ParseUnixCredentials(&messages[0])
		if err != nil || cred.Pid <= 1 || cred.Uid != uint32(os.Geteuid()) {
			return 0, protocolError
		}
		return int(cred.Pid), nil
	}
	return 0, ctx.Err()
}
