package httpapi

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

func canonicalDirectoryPath(fd uintptr) (string, error) {
	var path [unix.PathMax]byte
	_, _, err := unix.Syscall(unix.SYS_FCNTL, fd, unix.F_GETPATH, uintptr(unsafe.Pointer(&path[0])))
	if err != 0 {
		return "", err
	}
	return unix.ByteSliceToString(path[:]), nil
}
