package provider

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"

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
	if err := validateRunBoundary(req.Boundary); err != nil {
		return nil, err
	}
	if req.Boundary != nil && req.Boundary.Relay != nil {
		adapter, ok := d.driver.(*adapterDriver)
		if !ok {
			return nil, domain.Invalid
		}
		if err := adapter.validateRelayWorkspace(*req); err != nil {
			return nil, err
		}
	}
	caps := d.spec.Capabilities
	if req.Boundary != nil && len(req.Boundary.WorktreeMarkers) != 0 && (!caps.Workspace || req.CWD != req.Boundary.ProjectWorkDir) {
		return nil, domain.Invalid
	}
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
		if req.MCPToken != "" && strings.Contains(req.NativeSessionID, req.MCPToken) {
			return nil, domain.Invalid
		}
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
	out, err := d.run(ctx, req, redactedDriverEvents(event, token))
	if req.Boundary != nil && out.BoundaryEnforcement == "" {
		out.BoundaryEnforcement, out.BoundaryReason = domain.BoundaryUnavailable, "未收到驱动的执行边界回执"
	}
	if token != "" {
		out.Text = redactDriverText(out.Text, token)
		out.Reason = redactDriverText(out.Reason, token)
		out.BoundaryReason = redactDriverText(out.BoundaryReason, token)
		out.NativeSessionID = safeIdentifier(out.NativeSessionID, token)
		out.Accounting = redactAccounting(out.Accounting, token)
		if w := out.ContextWindow; w != nil && (strings.Contains(w.NativeSessionID, token) || strings.Contains(w.Generation, token) || strings.Contains(w.Model, token) || strings.Contains(string(w.Basis), token)) {
			out.ContextWindow = nil
		}
		out.UsageCalls = slices.Clone(out.UsageCalls)
		for i := range out.UsageCalls {
			call := &out.UsageCalls[i]
			call.Model = safeIdentifier(call.Model, token)
			if strings.Contains(string(call.CostBasis), token) {
				call.CostBasis = domain.UsageUnknown
			}
		}
		out.Tools = slices.Clone(out.Tools)
		for i := range out.Tools {
			out.Tools[i].Name = redactDriverText(out.Tools[i].Name, token)
			out.Tools[i].Summary = redactDriverText(out.Tools[i].Summary, token)
		}
	}
	return out, redactDriverError(err, token)
}

func (r *DriverRegistry) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	initial := domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: safeIdentifier(req.NativeSessionID, req.MCPToken)}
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
	out.NativeSessionID = safeIdentifier(out.NativeSessionID, token)
	out.Accounting = redactAccounting(out.Accounting, token)
	return out, redactDriverError(err, token)
}

func safeIdentifier(value, token string) string {
	if token != "" && strings.Contains(value, token) {
		return ""
	}
	return value
}

func redactAccounting(a *domain.InferenceAccounting, token string) *domain.InferenceAccounting {
	if a == nil || token == "" {
		return a
	}
	contains := func(id string) bool { return strings.Contains(id, token) }
	clean := *a
	if slices.ContainsFunc(a.ResponseIDs, contains) {
		clean.ResponseIDs = slices.DeleteFunc(slices.Clone(a.ResponseIDs), contains)
	}
	if c := a.Cost; c != nil && (contains(c.Amount) || contains(c.Currency) || contains(string(c.Basis))) {
		clean.Cost = nil
	}
	return &clean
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
	var mu sync.Mutex
	var redaction activityRedaction
	return func(e domain.ProviderEvent) error {
		e.NativeSessionID = safeIdentifier(e.NativeSessionID, token)
		if e.Activity != nil {
			activity := *e.Activity
			mu.Lock()
			defer mu.Unlock()
			redaction.apply(&activity, token)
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
