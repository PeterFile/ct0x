package provider

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestNativeDefaultsAndProjectContext(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	req := domain.RunRequest{ProviderID: "codex", CWD: root, SessionID: "native-defaults"}
	profile := t.TempDir()
	config := []byte("approval_policy=\"on-request\"\n")
	if err := os.WriteFile(filepath.Join(home, "config.toml"), config, 0600); err != nil {
		t.Fatal(err)
	}
	cmd, err := codexCommand("/bin/echo", profile, root, req)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/bin/echo" || !slices.Contains(cmd.Env, "CODEX_HOME="+profile) || strings.Contains(strings.Join(cmd.Args, " "), "approval_policy") || strings.Contains(strings.Join(cmd.Args, " "), "sandbox") {
		t.Error("Codex 没有使用原始配置和权限")
	}
	if data, err := os.ReadFile(filepath.Join(profile, "config.toml")); err != nil || string(data) != string(config) {
		t.Fatal("配置快照不符")
	}
	if err := os.WriteFile(filepath.Join(profile, "config.toml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "config.toml")); err != nil || string(data) != string(config) {
		t.Fatal("修改了用户配置")
	}
	p := New("", "", root)
	r, err := NewProductionRegistry(p, root, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"codex", "claude", "opencode"} {
		if r.OrdinaryKernelRun(id) || r.SupportsNativeExecution(id) || r.SupportsWorktreeVolumeExecution(id) {
			t.Errorf("%s 仍启动平台沙箱", id)
		}
	}
	if !r.OrdinaryKernelRun("pi") {
		t.Fatal("Pi 的运行策略发生变化")
	}
}
