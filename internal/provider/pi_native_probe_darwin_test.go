package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestDarwinInstalledPiControlProbe(t *testing.T) {
	installed := filepath.SplitList(os.Getenv("AW_TEST_PI_INSTALL_BINDINGS"))
	if len(installed) == 0 {
		t.Skip("set AW_TEST_PI_INSTALL_BINDINGS to two local standalone Pi executables")
	}
	if len(installed) != 2 {
		t.Fatal("the fixture needs two installed Pi executables")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", home)
	versions := make(map[string]bool)
	for _, path := range installed {
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(filepath.Dir(canonical)), func(t *testing.T) {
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
				t.Fatalf("the installation did not prove its native control handshake: install=%s account=%s evidence=%q readiness=%+v error=%v",
					status.Install, status.Account, status.Evidence, status.NativeExecution, err)
			}
			resources, err := checkedDarwinPiArtifacts(t.Context(), binding)
			if err != nil || len(resources) != 3 {
				t.Fatalf("the current installation did not bind its resources: %v", err)
			}
			if status.NativeExecution == nil || status.NativeExecution.Ready || !strings.Contains(status.NativeExecution.Reason, "登录配置") ||
				!p.SupportsWorktreeVolumeExecution("pi") {
				t.Fatalf("the empty profile must still require the selected account: %+v", status.NativeExecution)
			}
			choice, err := p.BindProviderChoice(t.Context(), "pi", domain.ProviderBinary{Path: status.Path, Version: status.Version})
			if err != nil || choice.ContentSHA256 != binding.contentSHA256 {
				t.Fatalf("the verified installation was not selectable: %v", err)
			}
			synthetic := *binding
			synthetic.piAccount.model = domain.PiModel{Provider: "anthropic", Model: "synthetic"}
			synthetic.accountReady = true
			if ready := nativePiReadiness(&synthetic); !ready.Ready {
				t.Fatalf("the verified control handshake did not arm a ready multi-provider binding: %+v", ready)
			}
			if !p.SupportsNativeVerification("pi") || !p.SupportsDarwinVerification("pi") {
				t.Fatal("Pi did not expose native and Darwin verification support")
			}
			versions[binding.version()] = true
		})
	}
	if len(versions) != 2 {
		t.Fatal("two distinct Pi versions did not complete the fixture")
	}
}

func TestDarwinPiAssetReplacementInvalidatesBinding(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "resource")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	asset, _, err := readDarwinPiAsset(path)
	if err != nil {
		t.Fatal(err)
	}
	binding := &executableBinding{piNative: piNativeBinding{assets: [3]piNativeAsset{asset, asset, asset}, candidate: true, ready: true}}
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
		t.Fatal("a symlink preserved the resource identity")
	}
	if _, err := checkedDarwinPiArtifacts(context.Background(), binding); err == nil {
		t.Fatal("the displaced resource was admitted")
	}
}
