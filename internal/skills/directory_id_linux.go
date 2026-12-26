package skills

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func directoryID(root *os.Root) string {
	file, err := root.Open(".")
	if err != nil {
		return ""
	}
	defer file.Close()
	const mask = unix.STATX_INO | unix.STATX_BTIME
	var stat unix.Statx_t
	if unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, mask, &stat) != nil || stat.Mask&mask != mask || stat.Ino == 0 || stat.Btime.Sec <= 0 {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d:%d:%d", stat.Dev_major, stat.Dev_minor, stat.Ino, stat.Btime.Sec, stat.Btime.Nsec)
}
