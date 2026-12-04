package provider

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const nativeWorkerRelayArg = "agent-workspace-native-stdio-relay"

type nativeWorkerRelay struct {
	listener *net.UnixListener
	worker   *os.File
	control  *net.UnixConn
}

func init() {
	if len(os.Args) != 3 || os.Args[1] != nativeWorkerRelayArg {
		return
	}
	if !filepath.IsAbs(os.Args[2]) {
		os.Exit(125)
	}
	if os.Getenv("AW_CODEX_CODE_MODE_FD") == "3" {
		_ = unix.Close(linuxCodexControlFD)
	}
	address := &net.UnixAddr{Name: os.Args[2], Net: "unix"}
	conn, err := net.DialUnix("unix", nil, address)
	if err != nil {
		os.Exit(125)
	}
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		_ = conn.CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, conn)
	_ = conn.Close()
	if err != nil {
		os.Exit(125)
	}
	os.Exit(0)
}

func newNativeWorkerRelay(privateDir string) (*nativeWorkerRelay, error) {
	socket := filepath.Join(privateDir, "executor.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	handles, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	worker := os.NewFile(uintptr(handles[0]), "native-worker-stdio")
	peer := os.NewFile(uintptr(handles[1]), "native-worker-peer")
	conn, err := net.FileConn(peer)
	_ = peer.Close()
	if err != nil {
		return nil, errors.Join(err, listener.Close(), worker.Close())
	}
	native := &nativeWorkerRelay{listener: listener, worker: worker, control: conn.(*net.UnixConn)}
	go native.serve()
	return native, nil
}

func (relay *nativeWorkerRelay) serve() {
	defer relay.control.Close()
	_ = relay.listener.SetDeadline(time.Now().Add(15 * time.Second))
	conn, err := relay.listener.AcceptUnix()
	_ = relay.listener.Close()
	if err != nil {
		return
	}
	defer conn.Close()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(relay.control, conn)
		_ = relay.control.CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(conn, relay.control)
	_ = conn.Close()
	<-done
}

func (relay *nativeWorkerRelay) close() {
	_ = relay.listener.Close()
	_ = relay.control.Close()
	_ = relay.worker.Close()
}
