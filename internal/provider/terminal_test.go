//go:build darwin || linux

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRestrictedTerminalDriver(t *testing.T) {
	testTerminalDriver(t, false)
}

func TestDirectTerminalDriver(t *testing.T) {
	testTerminalDriver(t, true)
}

func testTerminalDriver(t *testing.T, direct bool) {
	if !direct && !terminalSandboxAvailable() {
		if os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") == "1" {
			t.Fatal("terminal kernel sandbox is required")
		}
		t.Skip("terminal kernel sandbox is unavailable")
	}
	source := filepath.Join(t.TempDir(), "terminal-fixture")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", source, "./testdata/terminaladapter")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build terminal fixture: %v\n%s", err, out)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	entry := map[string]any{"id": "test-terminal", "path": source, "version": "1.0",
		"sha256": hex.EncodeToString(digest[:]), "transport": domain.TerminalTransport}
	if direct {
		entry["direct"] = true
	}
	raw, err := json.Marshal([]map[string]any{entry})
	if err != nil {
		t.Fatal(err)
	}
	runtime := t.TempDir()
	registry, err := NewProductionRegistry(nil, runtime, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	status, err := registry.ProbeProvider(t.Context(), "test-terminal")
	if err != nil || status.Install != domain.InstallPresent || status.Transport != domain.TerminalTransport || !status.Capabilities.Terminal || status.Capabilities.Direct != direct || status.MCPToolRoute || status.ObservedCapabilities != (domain.AdapterCapabilities{}) {
		t.Fatalf("terminal status = %+v, err = %v", status, err)
	}
	req := domain.RunRequest{ProviderID: "test-terminal", SessionID: "test", ClaimToken: "test", Prompt: "test", CWD: t.TempDir()}
	if receipt, err := registry.Run(t.Context(), req, func(domain.ProviderEvent) error { return nil }); receipt.State != domain.RunNotStarted || !errors.Is(err, domain.Unavailable) {
		t.Fatalf("terminal behaved as a message provider: %+v %v", receipt, err)
	}
	t.Setenv("AW_TERMINAL_HOST_ONLY", "synthetic")
	canary := filepath.Join(t.TempDir(), "synthetic-credential")
	if err := os.WriteFile(canary, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	start := domain.TerminalStart{ProviderID: "test-terminal", TerminalSize: domain.TerminalSize{Rows: 24, Cols: 80}}
	for _, test := range []string{"normal", "cancel", "unknown", "reject", "withdraw", "changed"} {
		t.Run(test, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			output := make(chan string, 16)
			ended := make(chan struct{}, 3)
			var lease domain.TerminalLease
			process, err := registry.OpenTerminal(ctx, start, domain.TerminalCallbacks{
				Bind: func(value domain.TerminalLease) error {
					lease = value
					if test == "reject" {
						return domain.Forbidden
					}
					if test == "withdraw" {
						cancel()
					}
					if test == "changed" {
						return os.Chmod(source, 0600)
					}
					return nil
				},
				Output:       func(data []byte) { output <- string(data) },
				Disconnected: func() { ended <- struct{}{} },
			})
			if test == "reject" || test == "withdraw" || test == "changed" {
				want := error(domain.Forbidden)
				switch test {
				case "withdraw":
					want = context.Canceled
				case "changed":
					want = domain.Unavailable
				}
				if process != nil || !lease.Bound() || !errors.Is(err, want) || len(output) != 0 {
					t.Fatalf("pre-permit %s: process=%v lease=%+v err=%v", test, process, lease, err)
				}
				if state, err := registry.InspectTerminal(t.Context(), start.ProviderID, lease); err != nil || state != domain.ProcessAbsent {
					t.Fatalf("pre-permit %s: process state=%s err=%v", test, state, err)
				}
				if entries, err := os.ReadDir(filepath.Join(runtime, "offline")); err != nil && !(direct && errors.Is(err, os.ErrNotExist)) || len(entries) != 0 {
					t.Fatalf("stopped launch retained its private directory: %v, %v", entries, err)
				}
				return
			}
			if err != nil || !lease.Bound() || direct && (lease.Process.PID <= 1 || lease.Worker != (domain.NativeWorkerIdentity{})) {
				t.Fatalf("terminal start: %+v %v", lease, err)
			}
			settled := make(chan domain.TerminalExit, 1)
			go func() { settled <- process.Wait() }()
			await := func(text string) {
				t.Helper()
				var seen strings.Builder
				for !strings.Contains(seen.String(), text) {
					select {
					case frame := <-output:
						seen.WriteString(frame)
					case <-ctx.Done():
						t.Fatalf("terminal output missing %q in %q: %v", text, seen.String(), ctx.Err())
					}
				}
			}
			send := func(text string) {
				t.Helper()
				if err := process.Input(ctx, []byte(text+"\n")); err != nil {
					t.Fatal(err)
				}
			}
			await("ready=24x80\n")
			if state, err := registry.InspectTerminal(ctx, start.ProviderID, lease); err != nil || state != domain.ProcessMatching {
				t.Fatalf("live terminal state=%s err=%v", state, err)
			}
			switch test {
			case "normal":
				for _, block := range [][]byte{nil, make([]byte, 4097)} {
					if err := process.Input(ctx, block); err == nil {
						t.Fatalf("terminal accepted %d bytes", len(block))
					}
				}
				if err := process.Resize(ctx, domain.TerminalSize{}); err == nil {
					t.Fatal("terminal accepted an invalid size")
				}
				if err := process.Resize(ctx, domain.TerminalSize{Rows: 42, Cols: 132}); err != nil {
					t.Fatal(err)
				}
				await("size=42x132\n")
				send("x\x1b[Aé")
				await("input=781b5b41c3a9\n")
				if direct {
					send("read " + canary)
					await("read=true\n")
				} else {
					send("probe " + canary)
					await("private=true read_denied=true fork_denied=true inherited=false\n")
				}
				send("finish")
				await("TASK SUCCEEDED")
			case "cancel":
				if err := process.Cancel(ctx); err != nil {
					t.Fatal(err)
				}
			case "unknown":
				send("unknown")
				select {
				case <-ended:
				case <-ctx.Done():
					t.Fatal("PTY closure did not notify")
				}
				select {
				case <-settled:
					t.Fatal("PTY closure masqueraded as an OS receipt")
				default:
				}
			}
			select {
			case exit := <-settled:
				if !exit.Drained || test == "normal" && (exit.Code == nil || *exit.Code != 0) ||
					test == "unknown" && (exit.Code == nil || *exit.Code != 7) || test == "cancel" && !exit.Cancelled {
					t.Fatalf("unexpected terminal receipt %+v", exit)
				}
			case <-ctx.Done():
				t.Fatal("terminal did not settle")
			}
			if state, err := registry.InspectTerminal(ctx, start.ProviderID, lease); err != nil || state != domain.ProcessAbsent {
				t.Fatalf("settled terminal state=%s err=%v", state, err)
			}
		})
	}
}
