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
	native := New(pi, codex, filepath.Join(root, "runtime"))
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
