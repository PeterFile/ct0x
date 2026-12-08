//go:build !darwin && !linux

package provider

import (
	"context"
	"net"

	"agentworkspace/internal/domain"
)

type adapterProxyConfig struct{}
type adapterProxy struct{}

func (p *adapterProxy) Close() error { return nil }

func startDarwinAdapterProxy(context.Context, adapterProxyConfig) (*adapterProxy, string, error) {
	return nil, "", domain.Unavailable
}

func startLinuxAdapterProxy(context.Context, string, adapterProxyConfig) (*adapterProxy, uint16, error) {
	return nil, 0, domain.Unavailable
}

func publicEgressConnect(context.Context, string) (net.Conn, error) {
	return nil, domain.Unavailable
}
