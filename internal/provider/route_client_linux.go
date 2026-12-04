package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func (*Provider) prepareMessageRoute(context.Context) (routeLaunch, error) {
	return routeLaunch{}, domain.Problem{Code: domain.Unavailable, Message: "Linux 尚未建立受保护的 Codex 模型路由"}
}
