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
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Ino == 0 || stat.Btim.Sec <= 0 {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d:%d:%d", stat.Dev, stat.Ino, stat.Gen, stat.Btim.Sec, stat.Btim.Nsec)
}
