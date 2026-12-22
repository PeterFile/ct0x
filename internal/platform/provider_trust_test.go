package platform_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type executionModeDriver struct {
	*connectionDriver
	kernel     bool
	discovered string
}

func (d executionModeDriver) Spec() domain.DriverSpec {
	spec := d.connectionDriver.Spec()
	spec.Capabilities.Direct, spec.Capabilities.OrdinaryKernel = !d.kernel, d.kernel
	spec.Capabilities.GatedLaunch, spec.Capabilities.MCPToolRoute, spec.Capabilities.Resume = true, true, true
	return spec
}

func (d executionModeDriver) Probe(ctx context.Context) (domain.ProviderStatus, error) {
	status, err := d.connectionDriver.Probe(ctx)
	status.DiscoveredExecutableIdentity = d.discovered
	status.MCPToolRoute, status.ObservedCapabilities.Resume = true, true
	return status, err
}

func TestProviderSnapshotExecutionMode(t *testing.T) {
	for _, tc := range []struct {
		name                string
		priorKernel, kernel bool
		discovered          string
		readOnly            bool
	}{
		{name: "kernel_to_direct", priorKernel: true},
		{name: "direct_to_kernel", kernel: true},
		{name: "kernel_to_direct_discovered", priorKernel: true, discovered: "unpinned"},
		{name: "kernel_to_direct_read", priorKernel: true, readOnly: true},
		{name: "direct_native_sandbox"},
		{name: "same_kernel", priorKernel: true, kernel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := executionModeDriver{&connectionDriver{id: "orbit", name: "Orbit"}, tc.kernel, tc.discovered}
			f := withAccountDrivers(t, newFixture(t), d)
			if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
				t.Fatal(err)
			}
			prior := readProviderStatus(t, f.s)
			prior.Capabilities.OrdinaryKernel, prior.Capabilities.Direct = tc.priorKernel, !tc.priorKernel
			if tc.discovered != "" {
				prior.ExecutableIdentity = tc.discovered
			}
			at := time.Unix(120, 0).UTC()
			prior.Trust, prior.TrustObservedAt = domain.OSKernelSandbox, &at
			prior.ObservedCapabilities = domain.AdapterCapabilities{Sandbox: true, Usage: true, MCP: true, PromptCacheKey: true}
			prior.CapabilityObservedAt = &at
			prior.Connectivity, prior.ConnectivityEvidence = domain.ConnectivityAvailable, &domain.ProviderConnectivityEvidence{Outcome: domain.ModelResponse, ObservedAt: at}
			prior.Connection.LastRun = &domain.ProviderRunEvidence{Selection: prior.Selection(), Connection: prior.Connection.ConnectionEvidence, Outcome: domain.ModelResponse, Trust: prior.Trust, ObservedAt: at}
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveProviderSnapshot(prior) }); err != nil {
				t.Fatal(err)
			}
			if !tc.readOnly {
				if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			got := readProviderStatus(t, f.s)
			if last := got.Connection.LastRun; last == nil || last.Trust != prior.Trust || last.Selection != prior.Selection() || !last.ObservedAt.Equal(at) {
				t.Fatalf("lost run history: %+v", last)
			}
			if !got.MCPToolRoute || !got.ObservedCapabilities.Resume || got.CapabilityObservedAt == nil || !got.CapabilityObservedAt.Equal(got.CheckedAt) {
				t.Errorf("lost current handshake: %+v", got.ObservedCapabilities)
			}
			if tc.priorKernel == tc.kernel {
				if got.Trust != prior.Trust || got.TrustObservedAt == nil || !got.TrustObservedAt.Equal(at) || got.ConnectivityEvidence == nil || !got.ObservedCapabilities.PromptCacheKey {
					t.Errorf("lost same-mode observations: %+v", got)
				}
				assertProviderObservation(t, got, domain.ConnectivityAvailable, true, true, false, true)
			} else if got.Trust != domain.TrustedLocal || got.TrustObservedAt != nil || got.Connectivity != domain.ConnectivityUnchecked || got.ConnectivityEvidence != nil || got.ObservedCapabilities != (domain.AdapterCapabilities{Resume: true}) {
				t.Errorf("inherited previous mode: trust=%s connectivity=%s observed=%+v", got.Trust, got.Connectivity, got.ObservedCapabilities)
			}
		})
	}
}

func TestBackupRouteExecutionMode(t *testing.T) {
	for _, tc := range []struct {
		name                                              string
		kernelPrimary, oldKernelBackup, downgraded, allow bool
	}{
		{name: "switched_backup", oldKernelBackup: true},
		{name: "fresh_downgrade", downgraded: true},
		{name: "unobserved_kernel_primary", kernelPrimary: true},
		{name: "direct_native_sandbox", allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			primary, backup := namedAccountDriver(f.p, "first"), namedAccountDriver(f.p, "orbit")
			primary.spec.Capabilities.OrdinaryKernel, primary.spec.Capabilities.Direct = tc.kernelPrimary, !tc.kernelPrimary
			primary.spec.Capabilities.GatedLaunch = true
			backup.spec.Capabilities.Direct, backup.spec.Capabilities.GatedLaunch = true, true
			f = withAccountDrivers(t, f, primary, backup)
			if err := f.s.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			m, err := f.s.SaveMember(f.ctx, f.scope, "", domain.MemberInput{Name: "成员", Role: "测试", ProviderID: "first", Model: "regular", Lifecycle: domain.Permanent}, key("member"))
			if err != nil {
				t.Fatal(err)
			}
			a, err := f.s.CreateProviderAccount(f.ctx, domain.ProviderAccountInput{ProviderID: "orbit", Label: "备用"}, key("account"))
			if err != nil {
				t.Fatal(err)
			}
			home := domain.AccountHome(f.serviceConfig.DataDir, a.ID)
			if err := os.WriteFile(filepath.Join(home, backup.spec.AccountSpec.CredentialFile), []byte("signed in"), 0600); err != nil {
				t.Fatal(err)
			}
			policy := domain.RoutingPolicy{MemberID: m.ID, AutoProvider: true, Providers: []domain.BackupProvider{{ProviderID: "orbit", AccountID: a.ID, Model: "regular"}}}
			if _, err := f.s.SaveRouting(f.ctx, policy, key("routing")); err != nil {
				t.Fatal(err)
			}
			statuses, err := f.s.Providers(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			at := time.Unix(120, 0).UTC()
			if err := f.db.Update(f.ctx, func(tx domain.Transaction) error {
				for _, status := range statuses {
					if tc.kernelPrimary {
						continue
					}
					if status.ID == "orbit" && tc.oldKernelBackup {
						status.Capabilities.Direct, status.Capabilities.OrdinaryKernel = false, true
					}
					status.Trust, status.TrustObservedAt = domain.OSKernelSandbox, &at
					if err := tx.SaveProviderSnapshot(status); err != nil {
						return err
					}
				}
				return tx.RecordRouteLimit(domain.ExecutionRoute{ProviderID: "first"}, "exhausted", domain.RouteLimit{Outcome: domain.ModelQuotaExhausted, ObservedAt: time.Now().UTC()})
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
				t.Fatal(err)
			}
			if tc.downgraded {
				status := connectionStatus(t, f.s, "orbit")
				later := at.Add(time.Minute)
				status.Trust, status.TrustObservedAt, status.ObservedCapabilities.Sandbox = domain.TrustedLocal, &later, false
				if err := f.db.Update(f.ctx, func(tx domain.Transaction) error { return tx.SaveProviderSnapshot(status) }); err != nil {
					t.Fatal(err)
				}
			}
			f.message(t, domain.MessageInput{Content: "验证备用路由", RecipientMemberIDs: []domain.ID{m.ID}}, key("send"))
			if tc.allow {
				if req := nextRun(t, f.p); req.ProviderID != "orbit" || req.AccountID != a.ID {
					t.Fatalf("wrong route: %s %s", req.ProviderID, req.AccountID)
				}
				waitProviderRun(t, f, m.ID, domain.RunSucceeded)
				return
			}
			waitFor(t, func() bool {
				select {
				case req := <-f.p.runs:
					t.Fatalf("downgraded to %s", req.ProviderID)
				default:
				}
				runs, err := f.s.AgentRuns(f.ctx, f.scope, m.ID, domain.PageQuery{})
				return err == nil && len(runs.Items) == 1 && runs.Items[0].State == domain.RunNotStarted && strings.Contains(runs.Items[0].Reason, "没有可用的备用账号")
			})
		})
	}
}
