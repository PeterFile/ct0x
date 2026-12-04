package localpty

import (
	"os"

	"golang.org/x/sys/unix"
)

func openSlave(master int) (*os.File, error) {
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		return nil, err
	}
	fd, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(master), uintptr(unix.TIOCGPTPEER), uintptr(unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY))
	if errno != 0 {
		return nil, errno
	}
	return os.NewFile(fd, "pty-slave"), nil
}
