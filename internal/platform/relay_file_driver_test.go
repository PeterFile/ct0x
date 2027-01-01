package platform

import (
	"path/filepath"
	"testing"

	"agentworkspace/internal/domain"
)

type relayFileProbe struct {
	domain.Provider
	spec          domain.DriverSpec
	gated, kernel bool
}

func (p relayFileProbe) Spec(id string) (domain.DriverSpec, bool) { return p.spec, id == p.spec.ID }
func (p relayFileProbe) Specs() []domain.DriverSpec               { return []domain.DriverSpec{p.spec} }
func (p relayFileProbe) GatesLaunch(id string) bool               { return p.gated && id == p.spec.ID }
func (p relayFileProbe) OrdinaryKernelRun(id string) bool         { return p.kernel && id == p.spec.ID }
func (p relayFileProbe) LaunchBootID() (string, error)            { return "test-boot", nil }

func TestRelayFileDriver(t *testing.T) {
	spec := domain.DriverSpec{ID: "local", Transport: "non-interactive", Capabilities: domain.DriverCapabilities{Workspace: true, OrdinaryKernel: true, GatedLaunch: true}}
	for _, change := range []string{"ok", "unknown", "network", "interactive", "ungated", "no-kernel", "account", "account-revision", "extra-tool", "unbound"} {
		t.Run(change, func(t *testing.T) {
			probe := relayFileProbe{spec: spec, gated: true, kernel: true}
			status := domain.ProviderStatus{DriverSpec: spec, Install: domain.InstallPresent, Account: domain.AccountNotRequired,
				Path: "/fixture/driver", Version: "1", ExecutableIdentity: "fixture", BoundaryEnforcement: domain.BoundaryEnforced}
			route := domain.ExecutionRoute{ProviderID: spec.ID}
			switch change {
			case "unknown":
				probe.spec.ID = "other"
			case "network":
				status.Capabilities.Network = true
			case "interactive":
				status.Transport, probe.spec.Transport = "acp", "acp"
			case "ungated":
				probe.gated = false
			case "no-kernel":
				probe.kernel = false
			case "account":
				route.AccountID = "other"
			case "account-revision":
				route.AccountRevision = 1
			case "extra-tool":
				status.MCPToolRoute = true
			case "unbound":
				status.ExecutableIdentity = ""
			}
			if err := checkRelayFileDriver(probe, status, route); (err == nil) != (change == "ok") {
				t.Fatalf("unexpected driver admission: %v", err)
			}
		})
	}
}

func TestRelayFileLaunch(t *testing.T) {
	s := relayWorkService(t)
	for _, change := range []string{"ok", "absent", "other-step", "unspecified-network", "other-session", "account-revision", "extra-root"} {
		t.Run(change, func(t *testing.T) {
			w, out := relayTestStepFiles(t, s, "", "step-1.md", nil)
			var j directJob
			j.route.ProviderID = "local"
			j.turn.SessionID, j.turn.ClaimToken = newID(), string(newID())
			b := &domain.RunBoundary{ProjectWorkDir: filepath.Dir(out), Relay: &domain.RelayWorkspace{Output: "step-1.md"}}
			req := domain.RunRequest{ProviderID: j.route.ProviderID, SessionID: j.turn.SessionID, ClaimToken: j.turn.ClaimToken,
				Trust: domain.TrustedLocal, SingleUse: true, OrdinaryKernel: true, NetworkMode: domain.NetworkOffline, CWD: b.ProjectWorkDir, Boundary: b}
			switch change {
			case "absent":
				b.Relay = nil
			case "other-step":
				b.Relay.Output = "step-2.md"
			case "unspecified-network":
				req.NetworkMode = ""
			case "other-session":
				req.SessionID = newID()
			case "account-revision":
				req.AccountRevision = 1
			case "extra-root":
				b.ReadOnlyRoots = []string{req.CWD}
			}
			if err := w.checkRelayLaunch(j, req); (err == nil) != (change == "ok") {
				t.Fatalf("unexpected launch decision: %v", err)
			}
		})
	}
}

func TestRelayFileProtocol(t *testing.T) {
	if !allowRelayFileEvent(domain.ProviderEvent{Activity: &domain.ProviderActivity{Phase: domain.LiveCheckingReceipt}}) ||
		allowRelayFileEvent(domain.ProviderEvent{Activity: &domain.ProviderActivity{Tool: &domain.ProviderToolActivity{}}}) ||
		allowRelayFileEvent(domain.ProviderEvent{NativeSessionID: "unexpected"}) {
		t.Fatal("expected progress only")
	}
	r := domain.ExecutionReceipt{State: domain.RunSucceeded, Provider: &domain.ProviderRunEvidence{Trust: domain.ProviderSandbox, Outcome: domain.ModelResponse}}
	if !relayFileResponse(r) {
		t.Fatal("lost the raw adapter trust before service settlement")
	}
	r.ToolsCropped = true
	if relayFileResponse(r) {
		t.Fatal("accepted incomplete tool evidence")
	}
}
