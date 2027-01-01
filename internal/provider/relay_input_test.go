package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestAdapterRelayInput(t *testing.T) {
	requireProductionOfflineSandbox(t)
	path, _ := buildProductionOfflineFixture(t)
	driver, err := NewAdapterDriver(AdapterDescriptor{ID: "file-step", RuntimeDir: canonicalPath(t.TempDir()), Path: path, Version: "1", NoAccount: true,
		Transport: TransportNonInteractive, Timeout: 8 * time.Second, Capabilities: domain.DriverCapabilities{Workspace: true}})
	if err != nil {
		t.Fatal(err)
	}
	r := NewDriverRegistry()
	defer r.Close()
	if err := r.Register(driver); err != nil {
		t.Fatal(err)
	}
	first := relayFixtureRequest(t)
	noop := func(domain.ProviderEvent) error { return nil }
	for _, edit := range []func(*domain.RunRequest){
		func(v *domain.RunRequest) { v.OrdinaryKernel = false },
		func(v *domain.RunRequest) {
			v.MCPURL = "http://127.0.0.1:7310/api/v1/member-tools/mcp"
			v.MCPToken = v.ClaimToken
		},
	} {
		invalid := first
		edit(&invalid)
		for _, run := range []func(context.Context, domain.RunRequest, func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error){r.Run, driver.Run} {
			receipt, err := run(t.Context(), invalid, func(domain.ProviderEvent) error { t.Error("未经授权启动"); return domain.Invalid })
			if !errors.Is(err, domain.Invalid) || receipt.State != domain.RunNotStarted || receipt.Process.PID != 0 {
				t.Fatal("额外授权未被拒绝", err)
			}
		}
	}
	start, err := r.Run(t.Context(), first, noop)
	if err != nil || start.State != domain.RunSucceeded || start.Text != "已就地写入" || start.NativeSessionID != "" {
		t.Fatal("接力首步未完成", err, start.State, start.Reason)
	}
	if data, err := os.ReadFile(filepath.Join(first.CWD, "result.md")); err != nil || string(data) != "首步资料" {
		t.Fatal("首步未保存到预留文件", err)
	}
	invalid := relayFixtureRequest(t)
	invalid.Prompt = "接力收到会话"
	uncertain, err := r.Run(t.Context(), invalid, noop)
	if !errors.Is(err, protocolError) || uncertain.State != domain.RunUnknown || uncertain.NativeSessionID != "" || uncertain.Process.PID <= 1 {
		t.Fatal("接力错误接受新会话", err, uncertain.State)
	}
	req := relayFixtureRequest(t)
	input, output := filepath.Join(req.CWD, "input.md"), filepath.Join(req.CWD, "result.md")
	req.Prompt = "核对接力输入"
	req.Boundary.Relay.Input = "input.md"
	if err := os.WriteFile(input, []byte("原始资料"), 0400); err != nil {
		t.Fatal(err)
	}
	var process domain.ProcessIdentity
	receipt, err := r.Run(t.Context(), req, func(e domain.ProviderEvent) error {
		if e.Process != nil {
			process = *e.Process
		}
		return nil
	})
	if err != nil || process.PID <= 1 || receipt.Process != process || receipt.State != domain.RunSucceeded ||
		receipt.Text != "已读取且无法改写输入" || receipt.BoundaryEnforcement != domain.BoundaryEnforced {
		t.Fatalf("接力文件读写范围错误，状态 %s，反馈 %s，原因 %s，错误 %v", receipt.State, receipt.Text, receipt.Reason, err)
	}
	for file, want := range map[string]string{input: "原始资料", output: "整理：原始资料"} {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != want {
			t.Fatal("接力工作区文件内容错误", filepath.Base(file), err)
		}
	}
	if info, err := os.Stat(input); err != nil || info.Mode().Perm() != 0400 {
		t.Fatal("输入权限已改变", err)
	}
}

func relayFixtureRequest(t *testing.T) domain.RunRequest {
	t.Helper()
	work := filepath.Join(canonicalPath(t.TempDir()), "work")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "result.md"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	b := &domain.RunBoundary{ProjectWorkDir: work, Relay: &domain.RelayWorkspace{Output: "result.md"}}
	return domain.RunRequest{ProviderID: "file-step", SessionID: "relay", ClaimToken: "test-claim", CWD: work, SingleUse: true, OrdinaryKernel: true,
		NetworkMode: domain.NetworkOffline, Prompt: "接力首步", Boundary: b}
}

func TestAdapterRelayScope(t *testing.T) {
	req := relayFixtureRequest(t)
	d := &adapterDriver{AdapterDescriptor: AdapterDescriptor{NoAccount: true, Transport: TransportNonInteractive,
		Capabilities: domain.DriverCapabilities{Workspace: true, GatedLaunch: true, OrdinaryKernel: true}}, production: &productionAdapter{mode: adapterScoped}}
	if err := d.validateRelayWorkspace(req); err != nil {
		t.Fatal(err)
	}
	original := req.Boundary.Fingerprint()
	without := *req.Boundary
	without.Relay = nil
	if without.Fingerprint() == original {
		t.Fatal("缺少接力授权范围")
	}
	for name, edit := range map[string]func(*AdapterDescriptor){
		"interactive": func(cfg *AdapterDescriptor) { cfg.Transport = TransportACP },
		"direct":      func(cfg *AdapterDescriptor) { cfg.Capabilities.Direct = true },
		"unscoped":    func(cfg *AdapterDescriptor) { cfg.Capabilities.Workspace = false },
		"mcp":         func(cfg *AdapterDescriptor) { cfg.Capabilities.MCPToolRoute = true },
		"online":      func(cfg *AdapterDescriptor) { cfg.Capabilities.Network = true },
		"resume":      func(cfg *AdapterDescriptor) { cfg.Capabilities.Resume = true },
		"profiles":    func(cfg *AdapterDescriptor) { cfg.NoAccount = false },
	} {
		t.Run(name, func(t *testing.T) {
			config := d.AdapterDescriptor
			edit(&config)
			incompatible := &adapterDriver{AdapterDescriptor: config, production: d.production}
			if err := incompatible.validateRelayWorkspace(req); !errors.Is(err, domain.Invalid) {
				t.Fatal("不兼容的执行器进入接力", err)
			}
			if err := incompatible.validateRelayWorkspace(domain.RunRequest{Boundary: &without}); err != nil {
				t.Fatal("普通轮次被作为接力处理", err)
			}
		})
	}
	if err := os.Chmod(req.CWD, 0755); err != nil {
		t.Fatal(err)
	}
	if err := d.validateRelayWorkspace(req); !errors.Is(err, domain.Invalid) {
		t.Fatal("接受了非私有目录", err)
	}
	if err := os.Chmod(req.CWD, 0700); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*domain.RunRequest){
		"session": func(r *domain.RunRequest) { r.NativeSessionID = "prior" },
		"repeat":  func(r *domain.RunRequest) { r.SingleUse = false },
		"question": func(r *domain.RunRequest) {
			r.OpenQuestion = func(context.Context, domain.NativeQuestion) (domain.NativePrompt, error) {
				return domain.NativePrompt{}, nil
			}
		},
		"work":    func(r *domain.RunRequest) { r.CWD = t.TempDir() },
		"unbound": func(r *domain.RunRequest) { r.OrdinaryKernel = false },
		"account": func(r *domain.RunRequest) { r.AccountID = "other" },
		"network": func(r *domain.RunRequest) { r.NetworkMode = domain.NetworkPublicEgress },
		"tools":   func(r *domain.RunRequest) { r.MCPToken = "other" },
		"source":  func(r *domain.RunRequest) { r.Boundary.ReadOnlyRoots = []string{r.CWD} },
		"other":   func(r *domain.RunRequest) { r.Boundary.WritableRoots = []string{r.CWD} },
		"git":     func(r *domain.RunRequest) { r.Boundary.WorktreeMarkers = []string{filepath.Join(r.CWD, ".git")} },
		"path":    func(r *domain.RunRequest) { r.Boundary.Relay.Output = "../result.md" },
		"unknown": func(r *domain.RunRequest) { r.Boundary.Relay.Input = "missing.md" },
		"alias":   func(r *domain.RunRequest) { r.Boundary.Relay.Input = "result.md" },
	} {
		t.Run(name, func(t *testing.T) {
			test := req
			boundary, files := *req.Boundary, *req.Boundary.Relay
			test.Boundary, boundary.Relay = &boundary, &files
			edit(&test)
			if err := d.validateRelayWorkspace(test); !errors.Is(err, domain.Invalid) {
				t.Fatal("超出本次接力范围", err)
			}
		})
	}
	b := req.Boundary
	b.Relay.Input = "input.md"
	if original == b.Fingerprint() {
		t.Fatal("未区分只读输入")
	}
	input := filepath.Join(req.CWD, b.Relay.Input)
	other := filepath.Join(canonicalPath(t.TempDir()), "other.md")
	if err := os.WriteFile(other, []byte("外部资料"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, makeEntry := range []func() error{
		func() error { return os.Symlink(other, input) },
		func() error { return os.Link(other, input) },
		func() error { return os.Mkdir(input, 0700) },
		func() error { return os.WriteFile(input, nil, 0400) },
		func() error { return os.WriteFile(input, []byte("输入"), 0600) },
	} {
		if err := makeEntry(); err != nil {
			t.Fatal(err)
		}
		if err := d.validateRelayWorkspace(req); !errors.Is(err, domain.Invalid) {
			t.Fatal("错误文件获得许可", err)
		}
		if err := os.Remove(input); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(input, []byte("输入"), 0400); err != nil {
		t.Fatal(err)
	}
	if err := d.validateRelayWorkspace(req); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(req.CWD, "unlisted.md"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.validateRelayWorkspace(req); !errors.Is(err, domain.Invalid) {
		t.Fatal("允许额外的文件", err)
	}
}
