package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func buildProductionOfflineFixture(t *testing.T) (string, []byte) {
	t.Helper()
	source := filepath.Join(t.TempDir(), "offline-fixture")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", source, "./testdata/offlineadapter")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build offline adapter fixture: %v\n%s", err, out)
	}
	source, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	return source, binary
}

func requireProductionOfflineSandbox(t *testing.T) {
	t.Helper()
	if offlineSandboxAvailable() {
		return
	}
	if os.Getenv("AW_REQUIRE_OFFLINE_SANDBOX_TEST") == "1" {
		t.Fatal("offline kernel sandbox is required by this test run")
	}
	t.Skip("offline kernel sandbox is unavailable")
}

func TestProductionOfflineAdapters(t *testing.T) {
	requireProductionOfflineSandbox(t)
	source, fixture := buildProductionOfflineFixture(t)
	checksum := sha256.Sum256(fixture)
	protected := filepath.Join(t.TempDir(), "synthetic-credential")
	if err := os.WriteFile(protected, []byte("original fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	input, err := json.Marshal(map[string]string{"protected_file": protected, "address": listener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AW_ADAPTER_HOST_ONLY", "synthetic parent credential")
	for _, transport := range []AdapterTransport{TransportACP, TransportNonInteractive} {
		t.Run(string(transport), func(t *testing.T) {
			dir := t.TempDir()
			config, err := json.Marshal([]map[string]any{{
				"id": "offline-fixture", "version": "1.0.0", "path": source, "transport": transport,
				"sha256": hex.EncodeToString(checksum[:]),
			}})
			if err != nil {
				t.Fatal(err)
			}
			base := struct{ domain.Provider }{New("", "", dir)}
			registry, err := NewProductionRegistry(base, dir, string(config))
			if err != nil {
				t.Fatal(err)
			}
			defer registry.Close()
			status, err := registry.ProbeProvider(t.Context(), "offline-fixture")
			if err != nil || status.Install != domain.InstallPresent || status.Trust != domain.TrustedLocal ||
				status.Transport != string(transport) || status.Account != domain.AccountNotRequired || status.MCPToolRoute ||
				status.Capabilities != (domain.AdapterCapabilities{}) {
				t.Fatalf("pre-run status = %+v, err = %v", status, err)
			}
			req := domain.RunRequest{ProviderID: "offline-fixture", SessionID: "offline-verified", ClaimToken: "activity-claim",
				MCPToken: "activity-claim", MCPURL: "http://127.0.0.1:7310/api/v1/member-tools/mcp", Prompt: string(input),
				CWD: filepath.Dir(protected)}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var process domain.ProcessIdentity
			receipt, err := registry.Run(ctx, req, func(event domain.ProviderEvent) error {
				if event.Process != nil {
					process = *event.Process
				}
				return nil
			})
			if err != nil || receipt.State != domain.RunSucceeded || receipt.Text != "kernel proof" ||
				process.PID <= 1 || receipt.Process != process || receipt.Provider == nil ||
				receipt.Provider.Trust != domain.ProviderSandbox || receipt.Provider.Selection.Transport != string(transport) {
				t.Fatalf("sandboxed %s receipt = %+v, err = %v", transport, receipt, err)
			}
			children, err := os.ReadDir(dir)
			if err != nil || len(children) != 0 {
				t.Fatalf("private scope retained after terminal receipt: %v, err = %v", children, err)
			}
			body, err := os.ReadFile(protected)
			if err != nil || string(body) != "original fixture" {
				t.Fatalf("outside canary changed: %q, err = %v", body, err)
			}
			mode, err := os.Stat(protected)
			if err != nil || mode.Mode().Perm() != 0600 {
				t.Fatalf("outside canary permissions changed: %v, err = %v", mode, err)
			}
		})
	}
}

func TestProductionAdapterConfigIsClosed(t *testing.T) {
	dir := t.TempDir()
	base := struct{ domain.Provider }{New("", "", dir)}
	sha := strings.Repeat("1", 64)
	good := fmt.Sprintf(`{"id":"local-test","path":"/missing-program","transport":"acp","version":"1.0.0","sha256":"%s"}`, sha)
	for _, raw := range []string{
		"null",
		good,
		"[" + strings.Replace(good, `"id":"local-test"`, `"id":"codex"`, 1) + "]",
		"[" + strings.Replace(good, `"id":"local-test"`, `"id":"opencode"`, 1) + "]",
		"[" + strings.Replace(good, `"path":"/missing-program"`, `"path":"../missing-program"`, 1) + "]",
		"[" + strings.Replace(good, `"id":"local-test"`, `"id":"local-test","id":"another"`, 1) + "]",
		"[" + strings.Replace(good, `"transport":"acp"`, `"transport":"shell"`, 1) + "]",
		"[" + strings.Replace(good, `"transport":"acp"`, `"transport":"acp","args":["-c","configuration"]`, 1) + "]",
		"[" + strings.Replace(good, `"version":"1.0.0"`, `"version":"1.0.0","env":["KEY=fixture"]`, 1) + "]",
		"[" + strings.Replace(good, sha, strings.Repeat("z", 64), 1) + "]",
		"[" + good + "," + good + "]",
	} {
		if _, err := NewProductionRegistry(base, dir, raw); err == nil {
			t.Errorf("unexpected acceptance of invalid startup configuration: %s", raw)
		}
	}
	r, err := NewProductionRegistry(base, dir, "["+good+"]")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	status, err := r.ProbeProvider(t.Context(), "local-test")
	if err != nil || status.Install != domain.InstallMissing || status.Account != domain.AccountUnknown {
		t.Fatalf("missing offline adapter status: %+v, err = %v", status, err)
	}
}

func TestProductionAdapterDigestRejectsChangedExecutable(t *testing.T) {
	requireProductionOfflineSandbox(t)
	dir := t.TempDir()
	source := filepath.Join(dir, "configured")
	_, body := buildProductionOfflineFixture(t)
	if err := os.WriteFile(source, body, 0700); err != nil {
		t.Fatal(err)
	}
	makeRegistry := func(sha [32]byte) *Registry {
		t.Helper()
		raw, err := json.Marshal([]map[string]any{{
			"id": "pinned-offline", "path": source, "transport": "acp", "version": "1.0.0",
			"sha256": hex.EncodeToString(sha[:]),
		}})
		if err != nil {
			t.Fatal(err)
		}
		r, err := NewProductionRegistry(struct{ domain.Provider }{New("", "", dir)}, dir, string(raw))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		return r
	}
	want := sha256.Sum256(body)
	wrong := want
	wrong[0] ^= 0xff
	mismatch, registered := makeRegistry(wrong), makeRegistry(want)
	if status, err := mismatch.ProbeProvider(t.Context(), "pinned-offline"); err != nil || status.Install != domain.InstallIncompatible {
		t.Fatalf("mismatched expected checksum status: %+v, err = %v", status, err)
	}
	if status, err := registered.ProbeProvider(t.Context(), "pinned-offline"); err != nil || status.Install != domain.InstallPresent {
		t.Fatalf("registered executable status: %+v, err = %v", status, err)
	}
	if err := os.WriteFile(source, []byte("substituted executable"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*Registry{mismatch, registered} {
		status, err := r.ProbeProvider(t.Context(), "pinned-offline")
		if err != nil || status.Install != domain.InstallIncompatible || status.Capabilities.Sandbox {
			t.Fatalf("replaced executable status: %+v, err = %v", status, err)
		}
		req := domain.RunRequest{ProviderID: "pinned-offline", SessionID: "pin-test", ClaimToken: "test-claim", Prompt: "test", CWD: dir}
		receipt, err := r.Run(t.Context(), req, func(domain.ProviderEvent) error {
			t.Error("pinned mismatch launched an executable")
			return nil
		})
		if !errors.Is(err, domain.Unavailable) || receipt.State != domain.RunNotStarted {
			t.Fatalf("replaced executable launched: %+v err = %v", receipt, err)
		}
	}
}

type fixtureRegistryNativeBase struct {
	domain.Provider
	worker domain.NativeWorkerIdentity
}

func (*fixtureRegistryNativeBase) SupportsNativeExecution(string) bool { return true }

func (b *fixtureRegistryNativeBase) InspectNativeWorker(_ context.Context, identity domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	b.worker = identity
	return domain.ProcessAbsent, nil
}

func TestProductionRegistryPreservesNativeExecution(t *testing.T) {
	dir := t.TempDir()
	base := &fixtureRegistryNativeBase{Provider: New("", "", dir)}
	raw := fmt.Sprintf(`[{"id":"offline","path":"/missing-offline-adapter","transport":"acp","version":"1","sha256":%q}]`, strings.Repeat("1", 64))
	r, err := NewProductionRegistry(base, dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if !r.SupportsNativeExecution("codex") || r.SupportsNativeExecution("offline") {
		t.Fatal("registry lost base native execution support or advertised an offline adapter as native")
	}
	worker := domain.NativeWorkerIdentity{PID: 42, StartedAt: "fixture"}
	if state, err := r.InspectNativeWorker(t.Context(), worker); err != nil || state != domain.ProcessAbsent || base.worker != worker {
		t.Fatalf("native worker inspection was not forwarded: %s, %v, %+v", state, err, base.worker)
	}
}
