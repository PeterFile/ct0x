package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestAdapterSessionRegistration(t *testing.T) {
	base := AdapterDescriptor{Capabilities: domain.DriverCapabilities{Direct: true}, ID: "custom-session", Transport: TransportACP, Path: filepath.Join(t.TempDir(), "client"), Timeout: time.Second}
	for _, tc := range []struct {
		method  string
		compact bool
	}{
		{"", true}, {"_compact", false}, {"session/prompt", true}, {"session/new", true},
		{"_foo//bar", true}, {"_compact\n", true}, {"_", true},
	} {
		d := base
		d.Capabilities.Compact, d.ACP.CompactMethod = tc.compact, tc.method
		if _, err := NewAdapterDriver(d); !errors.Is(err, domain.Invalid) {
			t.Fatalf("accepted inconsistent compaction method %q, enabled=%t: %v", tc.method, tc.compact, err)
		}
	}

	for _, compact := range []bool{false, true} {
		d := base
		d.Capabilities.Resume = true
		if compact {
			d.Capabilities.Compact, d.ACP.CompactMethod = true, "_workspace/compact"
		}
		driver, err := NewAdapterDriver(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := driver.(SessionCompactor); ok != compact {
			t.Fatalf("implementation present=%t for compact=%t", ok, compact)
		}
		r := NewDriverRegistry()
		t.Cleanup(func() { _ = r.Close() })
		if err := r.Register(driver); err != nil {
			t.Fatal(err)
		}
		spec, ok := r.Spec(d.ID)
		if !ok || spec.Capabilities.Compact != compact || !spec.Capabilities.Resume {
			t.Fatalf("registration dropped capabilities: %+v", spec)
		}
	}
}

func TestProductionACPContinuesAndCompactsExistingSession(t *testing.T) {
	requireProductionOfflineSandbox(t)
	source, body := buildProductionOfflineFixture(t)
	digest := sha256.Sum256(body)
	const id = "custom-session"
	config, err := json.Marshal([]map[string]any{{
		"id": id, "path": source, "version": "1.0.0", "sha256": hex.EncodeToString(digest[:]),
		"transport": "acp", "resume": true, "compact": true, "compact_method": "_workspace/compact",
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	open := func() *DriverRegistry {
		t.Helper()
		registry, err := NewProductionRegistry(nil, dir, string(config))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = registry.Close() })
		return registry
	}
	r := open()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	status, err := r.ProbeProvider(ctx, id)
	if err != nil || status.Install != domain.InstallPresent || !status.Capabilities.Resume || !status.Capabilities.Compact ||
		status.ObservedCapabilities.Resume || status.ObservedCapabilities.Compact {
		t.Fatalf("probe did not distinguish capabilities from evidence: %+v %v", status, err)
	}
	req := domain.RunRequest{ProviderID: id, SessionID: "platform", ClaimToken: "synthetic-claim", Prompt: "请确认离线协作探针", CWD: t.TempDir()}
	turn := func(want string) {
		t.Helper()
		var accepted, process int
		got, err := r.Run(ctx, req, func(e domain.ProviderEvent) error {
			if e.Process != nil {
				process++
				if e.Process.PID <= 1 || e.Selection.ID != id || !e.Selection.Bound() {
					t.Fatal("invalid launch binding")
				}
			}
			if e.AcceptedAt != nil {
				accepted++
				if e.NativeSessionID != "local-fixture" {
					t.Fatalf("invalid session at acceptance: %q", e.NativeSessionID)
				}
			}
			return nil
		})
		if err != nil || got.State != domain.RunSucceeded || got.Text != want || got.NativeSessionID != "local-fixture" ||
			accepted != 1 || process != 1 || got.Provider == nil || got.Provider.Selection.ID != id || got.Provider.Trust != domain.ProviderSandbox {
			t.Fatalf("ACP turn: %+v %v, accepted=%d, processes=%d", got, err, accepted, process)
		}
		req.NativeSessionID = got.NativeSessionID
	}
	turn("离线适配器已回复")
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = open()
	turn("continued 离线适配器已回复")

	var bound domain.ProviderEvent
	compact := domain.RunRequest{ProviderID: id, SessionID: req.SessionID, CWD: req.CWD, NativeSessionID: req.NativeSessionID, OrdinaryKernel: true,
		BindCompaction: func(e domain.ProviderEvent) error {
			if e.Process == nil || bound.Process != nil || e.AcceptedAt != nil || e.Selection.ID != id {
				return domain.PreconditionFailed
			}
			bound = e
			return nil
		}}
	result, err := r.Compact(ctx, compact)
	if err != nil || result.State != domain.CompactionCompleted || result.NativeSessionID != req.NativeSessionID ||
		bound.Process == nil || result.Process != *bound.Process || result.Provider == nil || result.Provider.Selection != bound.Selection ||
		result.Provider.Trust != domain.ProviderSandbox || result.Provider.Outcome == domain.ModelResponse {
		t.Fatalf("ACP compact: %+v %v, bound=%+v", result, err, bound)
	}
	if state, err := r.Inspect(ctx, id, result.Process); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("compact process not released: %s %v", state, err)
	}
	turn("continued 离线适配器已回复")

	bound = domain.ProviderEvent{}
	compact.NativeSessionID = "missing"
	aborted, err := r.Compact(ctx, compact)
	if err == nil || aborted.State != domain.CompactionFailed || aborted.NativeSessionID != "missing" || bound.Process == nil {
		t.Fatalf("failed session/load left an unissued compaction pending: %+v %v", aborted, err)
	}
}
