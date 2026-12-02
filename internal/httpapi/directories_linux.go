package httpapi

import (
	"os"
	"strconv"
)

func canonicalDirectoryPath(fd uintptr) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
}
