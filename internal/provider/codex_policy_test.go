package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"agentworkspace/internal/domain"
)

func TestCodexPolicyDrivenFlagsAndConfig(t *testing.T) {
	verifier := &domain.NativeVerificationTarget{
		RequestID: "req-1", SubmissionID: "sub-1", Revision: strings.Repeat("a", 64),
	}
	cases := []struct {
		name      string
		req       domain.RunRequest
		wantWeb   string
		wantPlug  bool
	}{
		{
			name:     "default-offline",
			req:      domain.RunRequest{MCPURL: "http://127.0.0.1:8080" + domain.MemberMCPPath},
			wantWeb:  "disabled",
			wantPlug: false,
		},
		{
			name:     "explicit-offline",
			req:      domain.RunRequest{NetworkMode: domain.NetworkOffline, MCPURL: "http://127.0.0.1:8080" + domain.MemberMCPPath},
			wantWeb:  "disabled",
			wantPlug: false,
		},
		{
			name:     "public-egress",
			req:      domain.RunRequest{NetworkMode: domain.NetworkPublicEgress, MCPURL: "http://127.0.0.1:8080" + domain.MemberMCPPath},
			wantWeb:  "live",
			wantPlug: true,
		},
		{
			name: "verifier-mcp-forces-offline",
			req: domain.RunRequest{
				NetworkMode: domain.NetworkPublicEgress,
				MCPURL:      "http://127.0.0.1:8080" + domain.VerifierMCPPath,
			},
			wantWeb:  "disabled",
			wantPlug: false,
		},
		{
			name: "darwin-verification-forces-offline",
			req: domain.RunRequest{
				NetworkMode:        domain.NetworkPublicEgress,
				MCPURL:             "http://127.0.0.1:8080" + domain.MemberMCPPath,
				DarwinVerification: verifier,
			},
			wantWeb:  "disabled",
			wantPlug: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := codexAppServerArgs(tc.req)
			wantWebArg := `web_search="` + tc.wantWeb + `"`
			wantPlugArg := "features.plugins=false"
			if tc.wantPlug {
				wantPlugArg = "features.plugins=true"
			}
			for _, want := range []string{"features.view_image=true", wantWebArg, wantPlugArg} {
				if !slices.Contains(args, want) {
					t.Fatalf("codexAppServerArgs missing %q in %v", want, args)
				}
			}

			toml := nativeCodexTOMLConfig(tc.req, "code_mode_host = true\n", "")
			wantWebLine := `web_search = "` + tc.wantWeb + `"`
			wantPlugLine := "plugins = false"
			if tc.wantPlug {
				wantPlugLine = "plugins = true"
			}
			for _, want := range []string{"view_image = true", wantWebLine, wantPlugLine} {
				if !strings.Contains(toml, want) {
					t.Fatalf("nativeCodexTOMLConfig missing %q in:\n%s", want, toml)
				}
			}
		})
	}

	if !strings.Contains(routeControlConfig, `web_search = "disabled"`) || !strings.Contains(routeControlConfig, "plugins = false") {
		t.Fatalf("routeControlConfig changed unexpectedly:\n%s", routeControlConfig)
	}

	offScope := nativeScope{cwd: "/tmp/work", networkMode: domain.NetworkOffline}
	pubScope := nativeScope{cwd: "/tmp/work", networkMode: domain.NetworkPublicEgress}
	if offScope == pubScope {
		t.Fatal("nativeScope did not distinguish NetworkOffline and NetworkPublicEgress")
	}
}

func TestProviderSupportsNativeExecutionAndDarwinInspect(t *testing.T) {
	p := New("", "", t.TempDir())
	for _, id := range []string{"codex", "pi"} {
		want := runtime.GOOS == "linux" || runtime.GOOS == "darwin"
		if got := p.SupportsNativeExecution(id); got != want {
			t.Fatalf("SupportsNativeExecution(%q) = %t, want %t", id, got, want)
		}
	}
	if p.SupportsNativeExecution("claude") || p.SupportsNativeExecution("opencode") {
		t.Fatal("SupportsNativeExecution reported true for non-native provider")
	}
	if runtime.GOOS != "darwin" {
		return
	}

	ctx := context.Background()
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	childClosed := false
	defer func() {
		if !childClosed && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	procID, err := identify(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	seatbeltID := domain.NativeWorkerIdentity{
		PID:       procID.PID,
		PGID:      procID.PGID,
		StartedAt: procID.StartedAt,
		BootID:    procID.BootID,
		Sandbox:   "darwin-seatbelt",
	}
	if state, err := p.InspectNativeWorker(ctx, seatbeltID); err != nil || state != domain.ProcessMatching {
		t.Fatalf("live darwin-seatbelt worker: state=%q, err=%v", state, err)
	}

	for _, bad := range []domain.NativeWorkerIdentity{
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.LandlockABI = 4
			return x
		}(),
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.PGID = x.PID + 1
			return x
		}(),
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.PIDNamespace = "ns"
			return x
		}(),
		func() domain.NativeWorkerIdentity {
			x := seatbeltID
			x.Sandbox = "unknown"
			return x
		}(),
	} {
		if state, err := p.InspectNativeWorker(ctx, bad); err != nil || state != domain.ProcessMismatch {
			t.Fatalf("invalid identity %+v: state=%q, err=%v", bad, state, err)
		}
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	childClosed = true

	if state, err := p.InspectNativeWorker(ctx, seatbeltID); err != nil || state != domain.ProcessAbsent {
		t.Fatalf("exited darwin-seatbelt worker: state=%q, err=%v", state, err)
	}
	if dir, err := os.Getwd(); err == nil && filepath.Clean(dir) == "" {
		t.Fatal("unexpected empty cwd")
	}
}
