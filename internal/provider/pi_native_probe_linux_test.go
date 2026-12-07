package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestLinuxInstalledPiControlProbe(t *testing.T) {
	executable := os.Getenv("AW_TEST_NATIVE_PI_BINARY")
	if executable == "" {
		if os.Getenv("AW_REQUIRE_LINUX_SANDBOX") == "1" {
			t.Fatal("set AW_TEST_NATIVE_PI_BINARY to the installed standalone Pi binary")
		}
		t.Skip("set AW_TEST_NATIVE_PI_BINARY to an installed standalone Pi executable")
	}
	canonical, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", home)
	p := New(canonical, "", t.TempDir())
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	status, err := p.ProbeProvider(t.Context(), "pi")
	binding, _ := p.observedExecutable("pi")
	if err != nil || status.Account == domain.AccountLoggedIn || binding == nil ||
		!binding.piNative.ready || !binding.current() || binding.selection != status.Selection() {
		t.Fatalf("Linux Pi did not pass the empty-profile control handshake: install=%s account=%s evidence=%q readiness=%+v error=%v",
			status.Install, status.Account, status.Evidence, status.NativeExecution, err)
	}
	assets, err := checkedLinuxPiArtifacts(t.Context(), binding)
	if err != nil || len(assets) < 2 {
		t.Fatalf("Linux Pi did not bind package assets: len=%d error=%v", len(assets), err)
	}
	if status.NativeExecution == nil || status.NativeExecution.Ready || !strings.Contains(status.NativeExecution.Reason, "登录配置") {
		t.Fatalf("empty profile must still require account configuration: %+v", status.NativeExecution)
	}
	synthetic := *binding
	synthetic.piAccount.model = domain.PiModel{Provider: "anthropic", Model: "synthetic"}
	synthetic.accountReady = true
	if ready := nativePiReadiness(&synthetic); !ready.Ready {
		t.Fatalf("verified Linux control handshake did not arm multi-provider readiness: %+v", ready)
	}
}

func TestLinuxPiAssetReplacementInvalidatesBinding(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "resource")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	asset, _, err := readLinuxPiAsset(path)
	if err != nil {
		t.Fatal(err)
	}
	binding := &executableBinding{piNative: piNativeBinding{assets: [3]piNativeAsset{asset, asset}, candidate: true, ready: true}}
	if !binding.current() {
		t.Fatal("original resource did not match its binding")
	}
	if err := os.Rename(path, path+".replaced"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".replaced", path); err != nil {
		t.Fatal(err)
	}
	if binding.current() {
		t.Fatal("symlink replacement preserved the resource identity")
	}
	if _, err := checkedLinuxPiArtifacts(context.Background(), binding); err == nil {
		t.Fatal("replaced Linux Pi resource was admitted")
	}
}
