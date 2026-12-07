//go:build darwin

package provider

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const darwinWorkerRelayArg = "agent-workspace-darwin-stdio-relay"

type darwinWorkerRelay struct {
	socket   string
	listener *net.UnixListener
	worker   *os.File
	peer     *net.UnixConn
	done     chan struct{}
}

func init() {
	if len(os.Args) != 3 || os.Args[1] != darwinWorkerRelayArg {
		return
	}
	if !filepath.IsAbs(os.Args[2]) || filepath.Clean(os.Args[2]) != os.Args[2] {
		os.Exit(125)
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: os.Args[2], Net: "unix"})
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

func newDarwinWorkerRelay(ctx context.Context, dir string) (*darwinWorkerRelay, error) {
	socket := filepath.Join(dir, "w.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := listener.SetDeadline(deadline); err != nil {
			return nil, errors.Join(err, listener.Close())
		}
	}
	syscall.ForkLock.RLock()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(pair[0])
		unix.CloseOnExec(pair[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	worker := os.NewFile(uintptr(pair[0]), "darwin-native-worker")
	control := os.NewFile(uintptr(pair[1]), "darwin-native-control")
	peer, err := net.FileConn(control)
	_ = control.Close()
	if err != nil {
		return nil, errors.Join(err, worker.Close(), listener.Close())
	}
	relay := &darwinWorkerRelay{socket: socket, listener: listener, worker: worker,
		peer: peer.(*net.UnixConn), done: make(chan struct{})}
	go relay.serve()
	return relay, nil
}

func (relay *darwinWorkerRelay) serve() {
	defer close(relay.done)
	defer relay.peer.Close()
	control, err := relay.listener.AcceptUnix()
	_ = relay.listener.Close()
	if err != nil {
		return
	}
	defer control.Close()
	copyNativeModelTunnel(control, relay.peer, control)
}

func (relay *darwinWorkerRelay) close() {
	if relay == nil {
		return
	}
	_ = relay.listener.Close()
	_ = relay.peer.Close()
	_ = relay.worker.Close()
	<-relay.done
}
