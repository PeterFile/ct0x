package workspacefs

import "golang.org/x/sys/unix"

func renameProjectFile(fd int, from, to string, swap bool) error {
	flags := uint32(unix.RENAME_EXCL)
	if swap {
		flags = unix.RENAME_SWAP
	}
	return unix.RenameatxNp(fd, from, fd, to, flags)
}
