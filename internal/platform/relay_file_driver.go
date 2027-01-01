package platform

import "agentworkspace/internal/domain"

type relayFileTransport interface {
	domain.DriverCatalog
	domain.GatedLaunchProvider
	domain.OrdinaryKernelProvider
}

func checkRelayFileDriver(transport domain.Provider, status domain.ProviderStatus, route domain.ExecutionRoute) error {
	caps := domain.DriverCapabilities{Workspace: true, OrdinaryKernel: true, GatedLaunch: true}
	driver, ok := transport.(relayFileTransport)
	if !ok || status.ID != route.ProviderID || route.AccountID != "" || route.AccountRevision != 0 ||
		status.Transport != "non-interactive" || status.Capabilities != caps || status.AccountSpec != nil || status.MCPToolRoute ||
		status.Account != domain.AccountNotRequired || status.Install != domain.InstallPresent ||
		status.BoundaryEnforcement != domain.BoundaryEnforced || !status.Selection().Bound() {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "文件接力需要支持独立工作目录的本机离线执行器"}
	}
	spec, ok := driver.Spec(status.ID)
	if !ok || spec.ID != status.ID || spec.Transport != status.Transport || spec.Capabilities != caps || spec.AccountSpec != nil ||
		!driver.GatesLaunch(status.ID) || !driver.OrdinaryKernelRun(status.ID) {
		return domain.PreconditionFailed
	}
	return nil
}

func (w *relayWorkspace) checkRelayLaunch(j directJob, req domain.RunRequest) error {
	b := req.Boundary
	if b == nil || b.Relay == nil || b.Relay.Input != w.input.name || b.Relay.Output != w.output.name ||
		req.CWD != w.path || b.ProjectWorkDir != w.path || len(b.WorktreeMarkers)+len(b.WritableRoots)+len(b.ReadOnlyRoots) != 0 ||
		req.Trust != domain.TrustedLocal || !req.SingleUse || !req.OrdinaryKernel || req.NetworkMode != domain.NetworkOffline ||
		req.ProviderID != j.route.ProviderID || req.Model != j.route.Model || req.ThinkingLevel != j.route.ThinkingLevel ||
		req.SessionID == "" || req.SessionID != j.turn.SessionID || req.ClaimToken == "" || req.ClaimToken != j.turn.ClaimToken ||
		req.AccountID != "" || req.AccountRevision != 0 || req.AccountHome != "" || req.OpenQuestion != nil ||
		req.MCPURL != "" || req.MCPToken != "" || req.NativeSessionID != "" || req.NativeScope != nil ||
		req.WorktreeVolume != nil || req.TaskArtifacts != nil || req.BindCompaction != nil {
		w.Close()
		return domain.PreconditionFailed
	}
	return w.Check()
}

func allowRelayFileEvent(e domain.ProviderEvent) bool {
	a := e.Activity
	return e.NativeSessionID == "" && (a == nil || a.Tool == nil && !a.Delegated && a.SubareaID == "" && a.AttemptID == "")
}

func relayFileResponse(r domain.ExecutionReceipt) bool {
	return r.State == domain.RunSucceeded && r.Provider != nil && r.Provider.Trust == domain.ProviderSandbox && r.Provider.Outcome == domain.ModelResponse &&
		r.NativeSessionID == "" && r.Interruption == "" && r.WriteEvidence == "" && len(r.Tools) == 0 && !r.ToolsCropped
}
