package localsandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const permitByte = 'Y'
const maxPermitBytes = 128 << 10

type Attestation struct {
	mu        sync.Mutex
	socket    *os.File
	child     *os.File
	pidfd     int
	reading   bool
	ready     bool
	permitted bool
	closed    bool
}

func Attach(cmd *exec.Cmd) (*Attestation, error) {
	index, err := commandHelperIndex(cmd)
	if err != nil {
		return nil, err
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	a := &Attestation{
		socket: os.NewFile(uintptr(fds[0]), "sandbox-control"),
		child:  os.NewFile(uintptr(fds[1]), "sandbox-helper"),
		pidfd:  -1,
	}
	cmd.Args[index] = "3"
	cmd.ExtraFiles = []*os.File{a.child}
	return a, nil
}

func (a *Attestation) Ready(ctx context.Context) (receipt Receipt, err error) {
	a.mu.Lock()
	if a.closed || a.reading {
		a.mu.Unlock()
		return Receipt{}, fmt.Errorf("内核启动回执只能读取一次")
	}
	a.reading = true
	_ = a.child.Close()
	fd, err := unix.FcntlInt(a.socket.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	a.mu.Unlock()
	defer func() {
		if err != nil {
			_ = a.Close()
		}
	}()
	if err != nil {
		return Receipt{}, err
	}
	defer unix.Close(fd)
	if err := pollReady(ctx, fd); err != nil {
		return Receipt{}, err
	}

	receipt, pidfd, err := readReceipt(fd)
	if err != nil {
		return Receipt{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		_ = unix.Close(pidfd)
		return Receipt{}, fmt.Errorf("内核启动回执已关闭")
	}
	a.pidfd = pidfd
	a.ready = true
	return receipt, nil
}

func readReceipt(fd int) (Receipt, int, error) {
	var receipt Receipt
	var data [512]byte
	control := make([]byte, unix.CmsgSpace(4*2))
	n, cn, flags, _, err := unix.Recvmsg(fd, data[:], control, unix.MSG_CMSG_CLOEXEC)
	if err != nil {
		return receipt, -1, err
	}
	fds, err := receiptDescriptors(control[:cn])
	if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || err != nil || len(fds) != 1 || n == 0 {
		for _, descriptor := range fds {
			_ = unix.Close(descriptor)
		}
		return receipt, -1, fmt.Errorf("沙箱退出或返回了无效的内核回执")
	}
	pidfd := fds[0]
	if err := json.Unmarshal(data[:n], &receipt); err != nil {
		_ = unix.Close(pidfd)
		return receipt, -1, err
	}
	receipt.PID, err = pidfdPID(pidfd)
	if err == nil {
		err = validateNamespaces(receipt)
	}
	if err == nil {
		err = requireLive(pidfd)
	}
	if err != nil {
		_ = unix.Close(pidfd)
		return receipt, -1, err
	}
	return receipt, pidfd, nil
}

func receiptDescriptors(control []byte) ([]int, error) {
	messages, err := unix.ParseSocketControlMessage(control)
	if err != nil {
		return nil, err
	}
	var fds []int
	for _, item := range messages {
		rights, err := unix.ParseUnixRights(&item)
		if err != nil {
			return fds, err
		}
		fds = append(fds, rights...)
	}
	return fds, nil
}

func validateNamespaces(receipt Receipt) error {
	if receipt.LandlockABI < minimumLandlockABI {
		return ErrUnavailable
	}
	for kind, expected := range map[string]uint64{"pid": receipt.PIDNamespace, "net": receipt.NetworkNamespace} {
		host, err := namespaceInode(fmt.Sprintf("/proc/self/ns/%s", kind))
		if err != nil {
			return err
		}
		if expected == 0 || expected == host {
			return fmt.Errorf("内核沙箱未获得独立的 %s 命名空间", kind)
		}
	}
	return nil
}

func namespaceInode(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return 0, err
	}
	return st.Ino, nil
}

func pidfdPID(pidfd int) (int, error) {
	info, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", pidfd))
	if err != nil {
		return 0, err
	}
	pid := 0
	var levels []string
	for _, line := range strings.Split(string(info), "\n") {
		field, value, _ := strings.Cut(line, ":")
		switch field {
		case "Pid":
			pid, _ = strconv.Atoi(strings.TrimSpace(value))
		case "NSpid":
			levels = strings.Fields(value)
		}
	}
	if pid > 1 && len(levels) > 1 && levels[0] == strconv.Itoa(pid) && levels[len(levels)-1] == "1" {
		return pid, nil
	}
	return 0, fmt.Errorf("内核回执未绑定存活的 PID 命名空间")
}

func (a *Attestation) Permit() error {
	return a.PermitWithEnvironment(nil)
}

func (a *Attestation) PermitWithEnvironment(env []string) error {
	packet := []byte{permitByte}
	if len(env) != 0 {
		data, err := json.Marshal(env)
		if err != nil {
			return err
		}
		if len(data) >= maxPermitBytes {
			return fmt.Errorf("内核沙箱启动环境过大")
		}
		packet = append(packet, data...)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.ready || a.permitted {
		return fmt.Errorf("内核沙箱尚未就绪或已放行")
	}
	if err := requireLive(a.pidfd); err != nil {
		return err
	}
	for {
		_, err := unix.SendmsgN(int(a.socket.Fd()), packet, nil, nil, unix.MSG_NOSIGNAL)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		a.permitted = true
		return nil
	}
}

func (a *Attestation) Alive() (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.ready {
		return false, fmt.Errorf("缺少可核验存活的 PID 命名空间句柄")
	}
	return pidfdAlive(a.pidfd)
}

func requireLive(fd int) error {
	alive, err := pidfdAlive(fd)
	if err != nil {
		return err
	}
	if !alive {
		return fmt.Errorf("%w: PID 命名空间已经结束", ErrUnavailable)
	}
	return nil
}

func pidfdAlive(fd int) (bool, error) {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		_, err := unix.Poll(fds, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		break
	}
	events := fds[0].Revents
	if events&unix.POLLIN != 0 {
		return false, nil
	}
	if events != 0 {
		return false, fmt.Errorf("无法核验 PID 命名空间句柄状态：%d", events)
	}
	return true, nil
}

func (a *Attestation) Stop() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.ready {
		return fmt.Errorf("缺少可停止的 PID 命名空间句柄")
	}
	err := unix.PidfdSendSignal(a.pidfd, unix.SIGKILL, nil, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

func (a *Attestation) Drained(ctx context.Context) error {
	a.mu.Lock()
	if a.closed || !a.ready {
		a.mu.Unlock()
		return fmt.Errorf("缺少可确认终止的 PID 命名空间句柄")
	}
	fd, err := unix.FcntlInt(uintptr(a.pidfd), unix.F_DUPFD_CLOEXEC, 0)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return pollReady(ctx, fd)
}

func (a *Attestation) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	_ = unix.Shutdown(int(a.socket.Fd()), unix.SHUT_RDWR)
	_ = a.child.Close()
	err := a.socket.Close()
	if a.pidfd >= 0 {
		err = errors.Join(err, unix.Close(a.pidfd))
	}
	return err
}

func pollReady(ctx context.Context, fd int) error {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := unix.Poll(fds, 50); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return err
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			return nil
		}
		if fds[0].Revents != 0 {
			return fmt.Errorf("内核沙箱回执通道提前终止")
		}
	}
}
