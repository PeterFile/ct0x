package localsandbox

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	seccompSyscall = 0
	seccompArch    = 4
	seccompArg0    = 16
	seccompArg1    = 24
	x32SyscallBit  = 0x40000000
)

type workerIPCPolicy struct {
	privateLoopback  bool
	isolateCompanion bool
}

func installWorkerIPC(policy workerIPCPolicy) error {
	var arch uint32
	switch runtime.GOARCH {
	case "amd64":
		arch = unix.AUDIT_ARCH_X86_64
	case "arm64":
		arch = unix.AUDIT_ARCH_AARCH64
	default:
		return fmt.Errorf("%w: seccomp 不支持此工作进程架构", ErrUnavailable)
	}
	if err := checkWorkerStdio(); err != nil {
		return err
	}

	loadWord := uint16(unix.BPF_LD | unix.BPF_W | unix.BPF_ABS)
	jumpEqual := uint16(unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K)
	kill := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_PROCESS}
	deny := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)}
	allow := unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW}
	filter := []unix.SockFilter{
		{Code: loadWord, K: seccompArch},
		{Code: jumpEqual, Jt: 1, K: arch},
		kill,
		{Code: loadWord, K: seccompSyscall},
		{Code: unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K, Jf: 1, K: x32SyscallBit},
		kill,
	}
	blocked := []uint32{unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER}
	if policy.isolateCompanion {
		blocked = append(blocked, unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PIDFD_GETFD)
	}
	for _, call := range blocked {
		filter = append(filter, unix.SockFilter{Code: jumpEqual, Jf: 1, K: call}, deny)
	}
	if policy.privateLoopback {
		filter = append(filter,
			unix.SockFilter{Code: jumpEqual, Jf: 6, K: unix.SYS_SOCKET},
			unix.SockFilter{Code: loadWord, K: seccompArg0},
			unix.SockFilter{Code: jumpEqual, Jt: 3, K: unix.AF_UNIX},
			unix.SockFilter{Code: jumpEqual, Jt: 2, K: unix.AF_INET},
			unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.AF_INET6},
			deny,
			allow,
		)
	} else {
		filter = append(filter,
			unix.SockFilter{Code: jumpEqual, Jf: 4, K: unix.SYS_SOCKET},
			unix.SockFilter{Code: loadWord, K: seccompArg0},
			unix.SockFilter{Code: jumpEqual, Jf: 1, K: unix.AF_UNIX},
			deny,
			allow,
		)
	}
	filter = append(filter,
		unix.SockFilter{Code: jumpEqual, Jf: 8, K: unix.SYS_SOCKETPAIR},
		unix.SockFilter{Code: loadWord, K: seccompArg0},
		unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.AF_UNIX},
		deny,
		unix.SockFilter{Code: loadWord, K: seccompArg1},
		unix.SockFilter{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: ^uint32(unix.SOCK_CLOEXEC | unix.SOCK_NONBLOCK)},
		unix.SockFilter{Code: jumpEqual, Jt: 2, K: unix.SOCK_STREAM},
		unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.SOCK_SEQPACKET},
		deny,
		allow,
	)
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	result, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&program)))
	runtime.KeepAlive(filter)
	if errno != 0 {
		return fmt.Errorf("%w: seccomp: %w", ErrUnavailable, errno)
	}
	if result != 0 {
		return fmt.Errorf("%w: 无法同步工作进程的 seccomp 策略", ErrUnavailable)
	}
	return nil
}

func checkWorkerStdio() error {
	for fd := 0; fd < 3; fd++ {
		var stat unix.Stat_t
		if err := unix.Fstat(fd, &stat); err != nil {
			return err
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFSOCK {
			continue
		}
		if err := checkWorkerStdioSocket(fd); err != nil {
			return fmt.Errorf("工作进程标准流 %d：%w", fd, err)
		}
	}
	return nil
}

func checkWorkerStdioSocket(fd int) error {
	kind, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil {
		return err
	}
	if kind != unix.SOCK_STREAM && kind != unix.SOCK_SEQPACKET {
		return fmt.Errorf("标准流要求预连接的匿名 Unix 套接字")
	}
	for _, call := range []uintptr{unix.SYS_GETSOCKNAME, unix.SYS_GETPEERNAME} {
		var address unix.RawSockaddrUnix
		addressSize := uint32(unix.SizeofSockaddrUnix)
		_, _, errno := unix.Syscall(call, uintptr(fd), uintptr(unsafe.Pointer(&address)), uintptr(unsafe.Pointer(&addressSize)))
		if errno != 0 {
			return errno
		}
		if address.Family != unix.AF_UNIX || addressSize != uint32(unsafe.Offsetof(address.Path)) {
			return fmt.Errorf("标准流要求预连接的匿名 Unix 套接字")
		}
	}
	return nil
}
