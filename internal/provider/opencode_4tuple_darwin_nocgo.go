//go:build darwin && !cgo

package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func verifyOpenCodeServerOwnership(context.Context, int, int, string) error {
	return domain.Problem{Code: domain.Unavailable, Message: "macOS OpenCode 端口归属核验需要启用 CGO"}
}
