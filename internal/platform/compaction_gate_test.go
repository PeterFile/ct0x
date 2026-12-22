package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/platform"
	"agentworkspace/internal/provider"
)

type gatedCompactionDriver struct {
	fixtureAgentDriver
	kernel  bool
	compact func(context.Context, domain.RunRequest) (domain.CompactionReceipt, error)
}

func (d gatedCompactionDriver) Spec() domain.DriverSpec {
	spec := installedProvider.DriverSpec
	spec.Capabilities.Compact, spec.Capabilities.GatedLaunch = true, true
	spec.Capabilities.Direct, spec.Capabilities.OrdinaryKernel = !d.kernel, d.kernel
	return spec
}

func (gatedCompactionDriver) Probe(context.Context) (domain.ProviderStatus, error) {
	return installedProvider, nil
}

func (d gatedCompactionDriver) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	return d.compact(ctx, req)
}

func gatedCompactionFixture(t *testing.T, kernel bool) (fixture, domain.ID, *gatedCompactionDriver, domain.ProcessIdentity) {
	t.Helper()
	f := newFixture(t)
	member := f.member(t, "压缩成员", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	_, run := postCompactionHistory(t, f, f.scope, member.ID, "压缩前记录", 1, false)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	registry := provider.NewDriverRegistry()
	d := &gatedCompactionDriver{fixtureAgentDriver: fixtureAgentDriver{f.p}, kernel: kernel}
	if err := registry.Register(d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	boot, err := registry.LaunchBootID()
	if err != nil {
		t.Fatal(err)
	}
	f.executor = registry
	return f, run.SessionID, d, domain.ProcessIdentity{PID: 542, PGID: 542, BootID: boot, StartedAt: "compact-start"}
}

func runGatedCompaction(t *testing.T, f *fixture, id domain.ID) domain.Session {
	t.Helper()
	startStructuredFixture(t, f, summaryGatewayFunc(fixtureSummary))
	if _, err := f.s.CompactSession(f.ctx, f.scope, id, key("compact")); err != nil {
		t.Fatal(err)
	}
	var session domain.Session
	waitFor(t, func() bool {
		page, err := f.s.Sessions(f.ctx, f.scope, domain.PageQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			if item.ID == id {
				session = item
				return item.CompactionState != domain.CompactionRequested || item.CompactionError != ""
			}
		}
		return false
	})
	return session
}

func TestGatedNativeCompactionBindsDirectDriver(t *testing.T) {
	for _, tc := range []struct {
		name            string
		kernel          bool
		reported, trust domain.TrustLevel
	}{
		{"direct", false, domain.OSKernelSandbox, domain.TrustedLocal},
		{"kernel", true, domain.TrustedLocal, domain.OSKernelSandbox},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, id, d, pid := gatedCompactionFixture(t, tc.kernel)
			d.compact = func(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
				if req.OrdinaryKernel != tc.kernel || req.Trust != domain.TrustedLocal {
					t.Errorf("unexpected launch trust: kernel=%t trust=%s", req.OrdinaryKernel, req.Trust)
				}
				selection := installedProvider.Selection()
				if req.BindCompaction != nil {
					if err := req.BindCompaction(domain.ProviderEvent{Process: &pid, Selection: selection}); err != nil {
						return domain.CompactionReceipt{}, err
					}
				}
				f.p.inspect.Store(domain.ProcessAbsent)
				return domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: req.NativeSessionID, Process: pid,
					Provider: &domain.ProviderRunEvidence{Selection: selection, ObservedAt: time.Now().UTC(), Trust: tc.reported}}, nil
			}
			session := runGatedCompaction(t, &f, id)
			if session.CompactionState != domain.CompactionCompleted {
				t.Fatalf("compaction state=%s reason=%s", session.CompactionState, session.CompactionError)
			}
			status := readProviderStatus(t, f.s)
			if !status.ObservedCapabilities.Compact || status.Trust != tc.trust {
				t.Errorf("compaction evidence compact=%t trust=%s", status.ObservedCapabilities.Compact, status.Trust)
			}
			if err := f.db.View(f.ctx, func(r domain.Reader) error {
				history, err := r.SessionCompactions(f.scope, id, domain.PageQuery{})
				if err != nil || len(history.Items) != 1 {
					t.Fatalf("history=%+v error=%v", history, err)
				}
				launches, err := r.CompactionProcessEvents(f.scope, history.Items[0].RequestID)
				if err != nil || len(launches) != 1 {
					t.Fatalf("bound processes=%d error=%v", len(launches), err)
				}
				var launch struct {
					NodeID     domain.ExecutionNodeID `json:"node_id"`
					ProviderID string                 `json:"provider_id"`
					Process    domain.ProcessIdentity `json:"process"`
				}
				if err := json.Unmarshal(launches[0].Payload, &launch); err != nil || launch.NodeID != f.s.DefaultExecutionNode() || launch.ProviderID != "test" || launch.Process != pid {
					t.Fatalf("wrong launch=%+v error=%v", launch, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGatedNativeCompactionCrashRecovery(t *testing.T) {
	f, id, d, pid := gatedCompactionFixture(t, false)
	disk := &crashableCompactionStore{Store: f.db}
	started := make(chan struct{})
	d.compact = func(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
		if req.BindCompaction != nil {
			if err := req.BindCompaction(domain.ProviderEvent{Process: &pid, Selection: installedProvider.Selection()}); err != nil {
				t.Errorf("launch failed: %v", err)
			}
		}
		close(started)
		<-ctx.Done()
		return domain.CompactionReceipt{}, ctx.Err()
	}
	service, err := platform.New(f.serviceConfig, disk, f.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CompactSession(f.ctx, f.scope, id, key("compact")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("compaction never started")
	}
	disk.stopped.Store(true)
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	startStructuredFixture(t, &f, nil)
	if _, err := f.s.RecoverCompaction(f.ctx, f.scope, id, key("still live")); !errors.Is(err, domain.Conflict) {
		t.Fatalf("recovery accepted a live compaction after restart: %v", err)
	}
	f.p.inspect.Store(domain.ProcessAbsent)
	if _, err := f.s.RecoverCompaction(f.ctx, f.scope, id, key("stopped")); err != nil {
		t.Fatal(err)
	}
	successorSession(t, f, f.scope, id)
}

func TestGatedNativeCompactionReceipts(t *testing.T) {
	for _, tc := range []struct {
		name           string
		change         func(*domain.ProviderEvent, *domain.CompactionReceipt)
		live, fallback bool
	}{
		{name: "missing launch", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) { e.Process = nil }},
		{name: "wrong driver", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) { e.Selection.ID = "other" }},
		{name: "wrong boot", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) {
			e.Process.BootID = "other"
			r.Process = *e.Process
		}},
		{name: "wrong executable", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) {
			r.Provider.Selection.ExecutableIdentity = "other"
		}},
		{name: "wrong process", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) { r.Process.StartedAt = "other" }},
		{name: "missing evidence", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) { r.Provider = nil }},
		{name: "still live", live: true},
		{name: "failed but live", live: true, change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) { r.State = domain.CompactionFailed }},
		{name: "failed with unrelated process", change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) {
			r.State = domain.CompactionFailed
			r.Process.StartedAt = "other"
		}},
		{name: "failed before launch", fallback: true, change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) {
			e.Process = nil
			*r = domain.CompactionReceipt{State: domain.CompactionFailed, NativeSessionID: r.NativeSessionID}
		}},
		{name: "failed after exit", fallback: true, change: func(e *domain.ProviderEvent, r *domain.CompactionReceipt) {
			r.State, r.Provider = domain.CompactionFailed, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, id, d, pid := gatedCompactionFixture(t, false)
			d.compact = func(_ context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
				event := domain.ProviderEvent{Process: &pid, Selection: installedProvider.Selection()}
				receipt := domain.CompactionReceipt{State: domain.CompactionCompleted, NativeSessionID: req.NativeSessionID, Process: pid,
					Provider: &domain.ProviderRunEvidence{Selection: event.Selection, ObservedAt: time.Now().UTC()}}
				if tc.change != nil {
					tc.change(&event, &receipt)
				}
				if event.Process != nil && req.BindCompaction != nil {
					if err := req.BindCompaction(event); err != nil {
						return domain.CompactionReceipt{}, err
					}
				}
				if !tc.live {
					f.p.inspect.Store(domain.ProcessAbsent)
				}
				return receipt, nil
			}
			session := runGatedCompaction(t, &f, id)
			want := domain.CompactionRequested
			if tc.fallback {
				want = domain.CompactionReplaced
			}
			if session.CompactionState != want || readProviderStatus(t, f.s).ObservedCapabilities.Compact {
				t.Fatalf("compaction state=%s reason=%q want=%s without native evidence", session.CompactionState, session.CompactionError, want)
			}
		})
	}
}
