package workspacefs

import "golang.org/x/sys/unix"

func exchangeEntries(dir int, staged, target string) error {
	return unix.Renameat2(dir, staged, dir, target, unix.RENAME_EXCHANGE)
}
