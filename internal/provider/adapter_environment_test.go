package provider

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

const (
	adapterEnvironmentFixture = "adapter-environment-fixture"
	adapterAmbientMarker      = "AW_ADAPTER_ENV_AMBIENT_MARKER"
	adapterConfiguredMarker   = "AW_ADAPTER_ENV_CONFIGURED_MARKER"
	adapterConfiguredValue    = "synthetic-controller-value"
)

func TestGenericAdapterEnvironment(t *testing.T) {
	t.Setenv(adapterAmbientMarker, "synthetic-parent-value")
	t.Setenv(adapterConfiguredMarker, "synthetic-parent-configuration")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, transport := range []struct {
		id          AdapterTransport
		successMode string
	}{
		{TransportACP, "end"},
		{TransportNonInteractive, "success"},
	} {
		for _, tc := range []struct {
			name  string
			env   []string
			mode  string
			state domain.RunState
		}{
			{"default", nil, transport.successMode, domain.RunSucceeded},
			{"empty", []string{}, transport.successMode, domain.RunSucceeded},
			{"explicit", []string{adapterConfiguredMarker + "=" + adapterConfiguredValue}, transport.successMode, domain.RunSucceeded},
			{"default-cancelled", nil, "cancelled", domain.RunAborted},
		} {
			t.Run(string(transport.id)+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				d := AdapterDescriptor{ID: "environment-fixture", Path: program, Transport: transport.id,
					Capabilities: domain.DriverCapabilities{Workspace: true},
					Args:         []string{"-test.run=^TestGenericAdapterEnvironmentFixtureProcess$", "--", adapterEnvironmentFixture, string(transport.id), tc.mode},
					Env:          tc.env, NoAccount: true, Timeout: 15 * time.Second}
				p := NewDriverRegistry()
				addTestAdapter(t, p, d)
				t.Cleanup(func() { _ = p.Close() })
				req := domain.RunRequest{ProviderID: d.ID, SessionID: "platform-session", CWD: dir,
					SystemPrompt: "trusted system instructions", Prompt: "fixture input", ClaimToken: fixtureClaim}

				ctx, cancel := context.WithTimeout(context.Background(), d.Timeout)
				defer cancel()
				if tc.state == domain.RunAborted {
					if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				var process domain.ProcessIdentity
				var cancelDone <-chan error
				got, err := p.Run(ctx, req, func(e domain.ProviderEvent) error {
					if e.Process == nil {
						return nil
					}
					process = *e.Process
					if _, err := os.Stat(filepath.Join(dir, "started")); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("fixture reached before the process identity callback: stat error=%v", err)
					}
					if tc.state == domain.RunAborted {
						done := make(chan error, 1)
						cancelDone = done
						go func(id domain.ProcessIdentity) {
							if !awaitFixture(ctx, dir, "input-received") {
								done <- ctx.Err()
								return
							}
							done <- p.Cancel(ctx, req.ProviderID, id, req.ClaimToken)
						}(process)
					}
					return nil
				})
				if cancelDone != nil {
					cancel()
					if err := <-cancelDone; err != nil {
						t.Errorf("cancel fixture: %v", err)
					}
				}

				if _, err := os.Stat(filepath.Join(dir, "ambient-marker-present")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("child ambient marker stat error=%v, want marker absent", err)
				}
				_, markerErr := os.Stat(filepath.Join(dir, "configured-marker-received"))
				wantConfigured := len(tc.env) > 0
				if (wantConfigured && markerErr != nil) || (!wantConfigured && !errors.Is(markerErr, os.ErrNotExist)) {
					t.Errorf("child configured marker stat error=%v, want marker present=%t", markerErr, wantConfigured)
				}
				if err != nil || got.State != tc.state || got.AcceptedAt == nil || got.FinishedAt == nil {
					t.Fatalf("receipt state=%s accepted=%t finished=%t err=%v, want state=%s with input and terminal evidence",
						got.State, got.AcceptedAt != nil, got.FinishedAt != nil, err, tc.state)
				}
				if process.PID <= 1 || got.Process != process || process.PGID != process.PID || process.BootID == "" || process.StartedAt == "" {
					t.Fatalf("receipt process=%+v, want bound process=%+v", got.Process, process)
				}
				if state, err := p.Inspect(context.Background(), req.ProviderID, process); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("process state=%s err=%v, want absent", state, err)
				}
				if tc.state == domain.RunAborted {
					if _, err := os.Stat(filepath.Join(dir, "cancel-received")); err != nil {
						t.Fatalf("fixture cancellation marker: %v", err)
					}
				}
			})
		}
	}
}

func TestGenericAdapterEnvironmentFixtureProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 3 || args[0] != adapterEnvironmentFixture {
		return
	}
	fixtureMark("started")
	if _, present := os.LookupEnv(adapterAmbientMarker); present {
		fixtureMark("ambient-marker-present")
	}
	if os.Getenv(adapterConfiguredMarker) == adapterConfiguredValue {
		fixtureMark("configured-marker-received")
	}
	if args[1] == string(TransportACP) {
		os.Exit(acpFixture(args[2]))
	}
	os.Exit(nonInteractiveFixture(args[2]))
}
