package provider

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"agentworkspace/internal/domain"
)

func (r *DriverRegistry) execution(ctx context.Context, req *domain.RunRequest) (*registeredDriver, error) {
	d, err := r.active(req.ProviderID)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.SessionID == "" || !filepath.IsAbs(req.CWD) || strings.ContainsRune(req.CWD, 0) {
		return nil, domain.Invalid
	}
	caps := d.spec.Capabilities
	if hasNamedAccount(*req) {
		if !caps.Accounts {
			return nil, domain.Problem{Code: domain.Unavailable, Message: "所选服务商不支持指定账号"}
		}
		if req.AccountRevision <= 0 || !nativeID.MatchString(string(req.AccountID)) ||
			!filepath.IsAbs(req.AccountHome) || filepath.Base(req.AccountHome) != string(req.AccountID) ||
			strings.ContainsRune(req.AccountHome, 0) || !d.auth.AccountAuthPresent(ctx, req.AccountHome) {
			return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "所选账号不可用，请检查登录状态和账号目录"}
		}
	}
	if req.MCPURL != "" || req.MCPToken != "" {
		if _, err := memberMCPBinding(req.MCPURL, req.MCPToken); err != nil {
			return nil, err
		}
		if !caps.MCPToolRoute {
			req.MCPURL, req.MCPToken = "", ""
		}
	}
	if req.OrdinaryKernel && !caps.OrdinaryKernel {
		return nil, domain.Invalid
	}
	req.OrdinaryKernel = caps.OrdinaryKernel && req.NativeScope == nil
	return d, nil
}

func (r *DriverRegistry) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	initial := domain.ExecutionReceipt{State: domain.RunNotStarted}
	token := req.MCPToken
	d, err := r.execution(ctx, &req)
	if err != nil {
		initial.Reason = err.Error()
		return initial, err
	}
	if req.Prompt == "" || req.NativeSessionID != "" && (!d.spec.Capabilities.Resume || !validDriverText(req.NativeSessionID)) {
		return initial, domain.Invalid
	}
	out, err := d.driver.Run(ctx, req, redactedDriverEvents(event, token))
	if token != "" {
		out.Text = redactDriverText(out.Text, token)
		out.Reason = redactDriverText(out.Reason, token)
		if strings.Contains(out.NativeSessionID, token) {
			out.NativeSessionID = ""
		}
		for i := range out.Tools {
			out.Tools[i].Name = redactDriverText(out.Tools[i].Name, token)
			out.Tools[i].Summary = redactDriverText(out.Tools[i].Summary, token)
		}
	}
	return out, redactDriverError(err, token)
}

func (r *DriverRegistry) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	initial := domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: req.NativeSessionID}
	token := req.MCPToken
	d, err := r.execution(ctx, &req)
	if err != nil {
		initial.Reason = err.Error()
		return initial, err
	}
	if d.compactor == nil {
		initial.Reason = "所选服务商不支持会话压缩"
		return initial, domain.Unavailable
	}
	if !validDriverText(req.NativeSessionID) {
		return initial, domain.Invalid
	}
	req.BindCompaction = redactedDriverEvents(req.BindCompaction, token)
	out, err := d.compactor.Compact(ctx, req)
	out.Reason = redactDriverText(out.Reason, token)
	return out, redactDriverError(err, token)
}

func redactDriverText(value, token string) string {
	if token == "" {
		return value
	}
	return strings.ReplaceAll(value, token, "[已脱敏]")
}

func redactDriverError(err error, token string) error {
	if err == nil || token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	var code domain.Code
	if !errors.As(err, &code) {
		code = domain.Unavailable
	}
	return domain.Problem{Code: code, Message: redactDriverText(err.Error(), token)}
}

func redactedDriverEvents(next func(domain.ProviderEvent) error, token string) func(domain.ProviderEvent) error {
	if next == nil || token == "" {
		return next
	}
	return func(e domain.ProviderEvent) error {
		if strings.Contains(e.NativeSessionID, token) {
			e.NativeSessionID = ""
		}
		if e.Activity != nil {
			activity := *e.Activity
			activity.Text = redactDriverText(activity.Text, token)
			if activity.Tool != nil {
				tool := *activity.Tool
				tool.Name = redactDriverText(tool.Name, token)
				tool.Summary = redactDriverText(tool.Summary, token)
				tool.Key = redactDriverText(tool.Key, token)
				activity.Tool = &tool
			}
			e.Activity = &activity
		}
		return next(e)
	}
}
