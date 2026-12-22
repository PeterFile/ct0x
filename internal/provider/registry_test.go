package provider

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type registryReservedBase struct{ domain.Provider }

func (registryReservedBase) ReservedProviderIDs() []string { return []string{"configured-base"} }

func TestRegistryRejectsReservedProviderIDsWithoutProbing(t *testing.T) {
	root := discoveryHome(t)
	marker := filepath.Join(root, "started")
	script := fmt.Sprintf("#!/bin/sh\n: > %q\n", marker)
	pi := packageFixture(t, "pi", script)
	codex := packageFixture(t, "codex", script)
	native := New(map[string]string{"pi": pi, "codex": codex}, filepath.Join(root, "runtime"))
	path := filepath.Join(root, "descriptor")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, id  string
		base      domain.Provider
		transport AdapterTransport
	}{
		{"pi", "pi", native, TransportACP},
		{"codex", "codex", native, TransportNonInteractive},
		{"opaque-native", "pi", struct{ domain.Provider }{native}, TransportACP},
		{"declared-base", "configured-base", registryReservedBase{native}, TransportNonInteractive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := AdapterDescriptor{ID: tc.id, Path: path, Transport: tc.transport, Timeout: time.Second}
			if registry, err := NewRegistry(tc.base, d); registry != nil || !errors.Is(err, domain.Conflict) {
				t.Fatalf("register %q: constructed=%t, error=%v, want conflict", d.ID, registry != nil, err)
			}
		})
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("registry construction reached a fixture executable: %v", err)
	}
}

func TestRegistryGatesLaunchForSelectedRoute(t *testing.T) {
	root := t.TempDir()
	native := New(nil, root)
	acp := AdapterDescriptor{ID: "offline-acp", Path: filepath.Join(root, "acp"), Transport: TransportACP, Timeout: time.Second}
	nonInteractive := AdapterDescriptor{ID: "offline-command", Path: filepath.Join(root, "command"), Transport: TransportNonInteractive, Timeout: time.Second}
	for _, tc := range []struct {
		name string
		base domain.Provider
	}{
		{name: "native", base: native},
		{name: "arbitrary", base: struct{ domain.Provider }{native}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry, err := NewRegistry(tc.base, acp, nonInteractive)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"pi", "codex", "offline-acp", "offline-command", "unregistered"} {
				want := id == acp.ID || id == nonInteractive.ID || (tc.name == "native" && (id == "pi" || id == "codex"))
				if got := registry.GatesLaunch(id); got != want {
					t.Errorf("GatesLaunch(%q) = %t, want %t", id, got, want)
				}
			}
		})
	}
}

func TestRetiredNativeExecutionRejectsWorktreeVolume(t *testing.T) {
	root := t.TempDir()
	native := New(nil, root)
	adapter := AdapterDescriptor{ID: "offline-acp", Path: filepath.Join(root, "acp"), Transport: TransportACP, Timeout: time.Second}
	registry, err := NewRegistry(native, adapter)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"codex", "pi", "offline-acp", "unregistered"} {
		assertRetiredLaunchRejected(t, registry, domain.RunRequest{
			ProviderID: id, SessionID: "fixture", ClaimToken: "fixture", Prompt: "test", CWD: root,
			WorktreeVolume: &domain.WorktreeVolumeExecution{WritableRoot: root},
		})
	}
}
