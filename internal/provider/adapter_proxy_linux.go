package provider

import (
	"context"
	"errors"
	"net"
	"os"

	"agentworkspace/internal/domain"
)

const linuxAdapterProxyPort uint16 = 31845

func startLinuxAdapterProxy(ctx context.Context, socketPath string, cfg adapterProxyConfig) (*adapterProxy, uint16, error) {
	proxy, err := startLinuxAdapterProxyWithPort(ctx, socketPath, linuxAdapterProxyPort, cfg)
	if err != nil {
		return nil, 0, err
	}
	return proxy, linuxAdapterProxyPort, nil
}

func startLinuxAdapterProxyWithPort(ctx context.Context, socketPath string, port uint16, cfg adapterProxyConfig) (*adapterProxy, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_ = port
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socketPath, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	proxy, err := newAdapterProxyOnListener(context.WithoutCancel(ctx), listener, cfg)
	if err != nil {
		return nil, err
	}
	return proxy, nil
}

func publicEgressConnect(ctx context.Context, destination string) (net.Conn, error) {
	return defaultLinuxPublicEgressDial().tunnel(ctx, "tcp", destination)
}

func startDarwinAdapterProxy(context.Context, adapterProxyConfig) (*adapterProxy, string, error) {
	return nil, "", domain.Unavailable
}
