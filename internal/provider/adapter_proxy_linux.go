package provider

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"agentworkspace/internal/domain"
)

const linuxAdapterProxyPort uint16 = 31845

func startLinuxAdapterProxy(ctx context.Context, socketPath string, cfg adapterProxyConfig) (*adapterProxy, uint16, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	listener, err := listenAdapterSocket(filepath.Dir(socketPath), filepath.Base(socketPath))
	if err != nil {
		return nil, 0, err
	}
	if err := os.Chmod(socketPath, 0600); err != nil {
		return nil, 0, errors.Join(err, listener.Close())
	}
	proxy, err := newAdapterProxyOnListener(context.WithoutCancel(ctx), listener, cfg)
	if err != nil {
		return nil, 0, err
	}
	return proxy, linuxAdapterProxyPort, nil
}

func listenAdapterSocket(dir, name string) (*net.UnixListener, error) {
	parent, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	path := filepath.Join("/proc/self/fd", strconv.FormatUint(uint64(parent.Fd()), 10), name)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	return listener, nil
}

func publicEgressConnect(ctx context.Context, destination string) (net.Conn, error) {
	return defaultLinuxPublicEgressDial().tunnel(ctx, "tcp", destination)
}

func startDarwinAdapterProxy(context.Context, adapterProxyConfig) (*adapterProxy, string, error) {
	return nil, "", domain.Unavailable
}
