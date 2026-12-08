//go:build !darwin && !linux

package provider

import (
	"context"
	"net/url"

	"agentworkspace/internal/domain"
)

func startClaudeProxy(context.Context, string, adapterProxyConfig, *url.URL) (*adapterProxy, string, string, uint16, error) {
	return nil, "", "", 0, domain.Unavailable
}

func buildClaudeSandboxCommand(claudeSandboxSpec) (claudeSandboxLaunch, error) {
	return claudeSandboxLaunch{}, domain.Unavailable
}
