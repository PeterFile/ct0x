package provider

import (
	"context"
	"net"

	"agentworkspace/internal/domain"
)

func startDarwinAdapterProxy(ctx context.Context, cfg adapterProxyConfig) (*adapterProxy, string, error) {
	listener, err := newDarwinLoopbackListener()
	if err != nil {
		return nil, "", err
	}
	proxy, err := newAdapterProxyOnListener(context.WithoutCancel(ctx), listener, cfg)
	if err != nil {
		return nil, "", err
	}
	return proxy, listener.Addr().String(), nil
}

func publicEgressConnect(ctx context.Context, destination string) (net.Conn, error) {
	return defaultDarwinPublicEgressDial().tunnel(ctx, "tcp", destination)
}

func startLinuxAdapterProxy(context.Context, string, adapterProxyConfig) (*adapterProxy, uint16, error) {
	return nil, 0, domain.Unavailable
}
