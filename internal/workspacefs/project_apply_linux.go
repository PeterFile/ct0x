package workspacefs

import "golang.org/x/sys/unix"

func renameProjectFile(fd int, from, to string, swap bool) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if swap {
		flags = unix.RENAME_EXCHANGE
	}
	return unix.Renameat2(fd, from, fd, to, flags)
}
