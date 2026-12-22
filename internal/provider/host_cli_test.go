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
	t.Setenv("CODEX_INTERNAL_ORIGINATOR_OVERRIDE", "native-client")
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "check.sh"), []byte("exit 0"), 0700); err != nil {
		t.Fatal(err)
	}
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
	if data, err := os.ReadFile(filepath.Join(profile, "hooks", "check.sh")); err != nil || string(data) != "exit 0" {
		t.Fatal("配置引用的 hooks 目录不可用")
	}
	for _, v := range cmd.Env {
		if strings.HasPrefix(v, "CODEX_INTERNAL_ORIGINATOR_OVERRIDE=") && v != "CODEX_INTERNAL_ORIGINATOR_OVERRIDE=native-client" {
			t.Fatal("覆盖了原生来源设置")
		}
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
	for _, arg := range piRPCArgs(root, "fixture", true) {
		switch arg {
		case "--no-context-files", "--no-extensions", "--no-approve", "--approve", "--no-skills":
			t.Errorf("Pi 覆盖了原生设置 %q", arg)
		}
	}
	if strings.Contains(string(piExtension), "setActiveTools") {
		t.Error("Pi 关闭了原生工具")
	}
	p := New("", "", root)
	r, err := NewProductionRegistry(p, root, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"codex", "pi", "claude", "opencode"} {
		if r.OrdinaryKernelRun(id) {
			t.Errorf("%s 仍启动平台沙箱", id)
		}
		assertRetiredLaunchRejected(t, r, domain.RunRequest{
			ProviderID: id, SessionID: "fixture", ClaimToken: "fixture", Prompt: "test", CWD: root,
			NativeScope: &domain.NativeExecutionScope{WorkingDir: root, Roots: []domain.NativeExecutionRoot{{Path: root}}},
		})
	}
}
