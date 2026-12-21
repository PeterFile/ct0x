package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func (r *Registry) CodexQuota(ctx context.Context, home string) (domain.AccountQuota, error) {
	if _, registered := r.selected["codex"]; registered {
		return domain.AccountQuota{Status: "unsupported"}, nil
	}
	if p, ok := r.base.(interface {
		CodexQuota(context.Context, string) (domain.AccountQuota, error)
	}); ok {
		return p.CodexQuota(ctx, home)
	}
	return domain.AccountQuota{Status: "unsupported"}, nil
}

func (r *Registry) ClaudeQuota(ctx context.Context, home string) (domain.AccountQuota, error) {
	if _, registered := r.selected["claude"]; registered {
		return domain.AccountQuota{Status: "unsupported"}, nil
	}
	if p, ok := r.base.(interface {
		ClaudeQuota(context.Context, string) (domain.AccountQuota, error)
	}); ok {
		return p.ClaudeQuota(ctx, home)
	}
	return domain.AccountQuota{Status: "unsupported"}, nil
}
