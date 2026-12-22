package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func main() {
	mode, err := unix.IoctlGetTermios(0, termiosRead)
	if err != nil {
		os.Exit(91)
	}
	mode.Iflag &^= unix.ICRNL | unix.IXON
	mode.Oflag &^= unix.OPOST
	mode.Lflag &^= unix.ICANON | unix.ECHO
	mode.Cc[unix.VMIN], mode.Cc[unix.VTIME] = 1, 0
	if unix.IoctlSetTermios(0, termiosWrite, mode) != nil {
		os.Exit(92)
	}
	sizes := make(chan os.Signal, 1)
	signal.Notify(sizes, syscall.SIGWINCH)
	defer signal.Stop(sizes)
	go func() {
		for range sizes {
			if value, err := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ); err == nil {
				fmt.Printf("size=%dx%d\n", value.Row, value.Col)
			}
		}
	}()
	value, err := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
	if err != nil {
		os.Exit(93)
	}
	fmt.Printf("ready=%dx%d\n", value.Row, value.Col)
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		line := lines.Text()
		switch {
		case strings.HasPrefix(line, "read "):
			data, err := os.ReadFile(strings.TrimPrefix(line, "read "))
			fmt.Printf("read=%t\n", err == nil && string(data) == "synthetic")
		case strings.HasPrefix(line, "probe "):
			_, readErr := os.ReadFile(strings.TrimPrefix(line, "probe "))
			spawnErr := exec.Command("/bin/true").Run()
			err := os.WriteFile("private-output", []byte("ok"), 0600)
			fmt.Printf("private=%t read_denied=%t fork_denied=%t inherited=%t\n", err == nil,
				errors.Is(readErr, os.ErrPermission) || errors.Is(readErr, os.ErrNotExist), errors.Is(spawnErr, os.ErrPermission), os.Getenv("AW_TERMINAL_HOST_ONLY") != "")
		case line == "finish":
			fmt.Println("\x1b[31mTASK SUCCEEDED\x1b[0m")
			return
		case line == "unknown":
			for _, fd := range []int{0, 1, 2} {
				_ = unix.Close(fd)
			}
			time.Sleep(800 * time.Millisecond)
			os.Exit(7)
		default:
			fmt.Printf("input=%x\n", line)
		}
	}
}
