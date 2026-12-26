package provider

import (
	"context"
	"sync"

	"agentworkspace/internal/domain"
)

func builtinDrivers(paths map[string]string, runtimeDir string) []AgentDriver {
	return []AgentDriver{
		newPiDriver(paths, runtimeDir),
		newCodexDriver(paths, runtimeDir),
		newClaudeDriver(paths, runtimeDir),
		newOpenCodeDriver(paths, runtimeDir),
	}
}

type codexDriver struct {
	cliBinary
	routes    *protectedRoutePool
	runMu     sync.Mutex
	codexRuns map[domain.ID]*codexRun
	closed    bool
}

func newCodexDriver(paths map[string]string, runtimeDir string) *codexDriver {
	spec := domain.DriverSpec{
		ID: "codex", DisplayName: "Codex", Transport: "app-server",
		SearchAliases:  []string{"openai", "chatgpt"},
		NativeSkillDir: ".codex/skills", ProtectedHomeEnvVars: []string{"CODEX_HOME"},
		Capabilities: domain.DriverCapabilities{
			Resume: true, Compact: true, Steer: true, Accounts: true, Quota: true, SubscriptionModels: true,
			MCPToolRoute: true, MachineModel: true, BinarySelection: true, Workspace: true, Network: true, Direct: true, GatedLaunch: true,
		},
		AccountSpec: &domain.AccountSpec{
			HomeEnvVar: "CODEX_HOME", CredentialFile: "auth.json",
			LoginCommandTemplate: `CODEX_HOME="$PWD" codex -c 'cli_auth_credentials_store="file"' login`,
		},
	}
	p := &codexDriver{
		cliBinary: newCLIBinary(paths, runtimeDir, spec, [3]int{0, 172, 0}),
		routes:    newProtectedRoutePool(), codexRuns: make(map[domain.ID]*codexRun),
	}
	p.versionPrefix = "codex-cli "
	p.allowMetadataLaunch = true
	p.requireSession = true
	return p
}

func (p *codexDriver) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return p.run(ctx, req, event, p, false)
}

func (p *codexDriver) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	return p.compact(ctx, req, p)
}

type piDriver struct {
	cliBinary
	routes         *protectedRoutePool
	machineOptions piMachineOptions
	piModel        domain.ConnectionModel
	piRouteBinding *executableBinding
	piRoute        *domain.RouteObservation
	runMu          sync.Mutex
	piRuns         map[domain.ID]*piRun
	closed         bool
}

func newPiDriver(paths map[string]string, runtimeDir string) *piDriver {
	spec := domain.DriverSpec{
		ID: "pi", DisplayName: "Pi", Transport: "rpc",
		NativeSkillDir: ".pi/agent/skills", ProtectedHomeEnvVars: []string{"PI_CODING_AGENT_DIR"},
		Capabilities: domain.DriverCapabilities{
			Resume: true, Compact: true, Steer: true, Accounts: true, ConnectionConfig: true,
			MCPToolRoute: true, MachineModel: true, BinarySelection: true, Workspace: true, Network: true, Direct: true, GatedLaunch: true,
		},
		AccountSpec: &domain.AccountSpec{
			HomeEnvVar: "PI_CODING_AGENT_DIR", CredentialFile: "auth.json",
			LoginCommandTemplate: `PI_CODING_AGENT_DIR="$PWD" pi`, LoginHint: "进入 Pi 后输入 /login",
		},
	}
	p := &piDriver{
		cliBinary: newCLIBinary(paths, runtimeDir, spec, [3]int{1, 5, 2}),
		routes:    newProtectedRoutePool(), piRuns: make(map[domain.ID]*piRun),
	}
	p.nativeCandidate = nativePiCandidate
	p.requireSession = true
	return p
}

func (p *piDriver) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return p.run(ctx, req, event, p, false)
}

func (p *piDriver) Compact(ctx context.Context, req domain.RunRequest) (domain.CompactionReceipt, error) {
	return p.compact(ctx, req, p)
}

type claudeDriver struct {
	cliBinary
	managedProcesses
	claudeCacheMu          sync.Mutex
	claudeCacheKeyRejected map[string]bool
}

func newClaudeDriver(paths map[string]string, runtimeDir string) *claudeDriver {
	spec := domain.DriverSpec{
		ID: "claude", DisplayName: "Claude Code", Transport: "stream-json",
		SearchAliases: []string{"anthropic"}, ProtectedHomeEnvVars: []string{"CLAUDE_CONFIG_DIR"},
		Capabilities: domain.DriverCapabilities{
			Resume: true, Accounts: true, Quota: true, SubscriptionModels: true,
			MCPToolRoute: true, BinarySelection: true, Workspace: true, Network: true, Direct: true, GatedLaunch: true,
		},
		AccountSpec: &domain.AccountSpec{
			HomeEnvVar: "CLAUDE_CONFIG_DIR", CredentialFile: ".credentials.json", SystemCredentials: true,
			LoginCommandTemplate: `CLAUDE_CONFIG_DIR="$PWD" claude auth login`,
		},
	}
	p := &claudeDriver{
		cliBinary:        newCLIBinary(paths, runtimeDir, spec, [3]int{2, 0, 0}),
		managedProcesses: newManagedProcesses(),
	}
	p.versionFromHandshake = true
	return p
}

func (p *claudeDriver) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return p.run(ctx, req, event, p, false)
}

type openCodeDriver struct {
	cliBinary
	managedProcesses
}

func newOpenCodeDriver(paths map[string]string, runtimeDir string) *openCodeDriver {
	spec := domain.DriverSpec{
		ID: "opencode", DisplayName: "OpenCode", Transport: string(TransportACP),
		Capabilities: domain.DriverCapabilities{
			Resume: true, MCPToolRoute: true, BinarySelection: true, Workspace: true, Network: true, Direct: true, GatedLaunch: true,
		},
	}
	p := &openCodeDriver{
		cliBinary:        newCLIBinary(paths, runtimeDir, spec, [3]int{1, 0, 0}),
		managedProcesses: newManagedProcesses(),
	}
	p.versionFromHandshake = true
	return p
}

func (p *openCodeDriver) Run(ctx context.Context, req domain.RunRequest, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	return p.run(ctx, req, event, p, false)
}
