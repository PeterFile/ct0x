//go:build darwin || linux

package localpty

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func Open() (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	slave, err := openSlave(fd)
	if err != nil {
		_ = unix.Close(fd)
		return nil, nil, err
	}
	return os.NewFile(uintptr(fd), "pty-master"), slave, nil
}

func Resize(master *os.File, rows, cols uint16) error {
	conn, err := master.SyscallConn()
	if err != nil {
		return err
	}
	var resizeErr error
	if err := conn.Control(func(fd uintptr) {
		resizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	}); err != nil {
		return err
	}
	return resizeErr
}

func Input(ctx context.Context, master *os.File, input []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := master.SetWriteDeadline(deadline); err != nil {
		return err
	}
	n, err := master.Write(input)
	if err == nil && n != len(input) {
		return io.ErrShortWrite
	}
	return err
}

func Output(master *os.File, emit func([]byte)) error {
	var block [4096]byte
	for {
		n, err := master.Read(block[:])
		if n > 0 {
			emit(block[:n])
		}
		if errors.Is(err, io.EOF) || errors.Is(err, unix.EIO) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
