package provider

import "time"

// ACPV1Protocol names stable-v1 stdio, not an enabled registry integration.
const (
	ACPV1Protocol Protocol = "acp_v1"
)

type ACPVendorProfile string

const (
	ACPGemini068   ACPVendorProfile = "gemini_0_68"
	ACPOpenCode119 ACPVendorProfile = "opencode_1_19"
)

// ACPOpenCodeProfile pins a caller-prepared private dependency directory D,
// whose basename must be opencode. Child XDG_CONFIG_HOME points to D's parent;
// the cache is private per run. HOME/XDG_DATA_HOME are not redirected.
type ACPOpenCodeProfile struct {
	ConfigDir  string
	LockSHA256 string
}

// ACPGeminiContextFile pins one host-selected instruction file, not a file grant.
type ACPGeminiContextFile struct {
	Path   string
	SHA256 string
}

// ACPGeminiContextManifest describes the complete ambient instruction closure
// for one canonical CWD and installed version. Active imports are not supported.
type ACPGeminiContextManifest struct {
	Version string
	CWD     string
	Files   []ACPGeminiContextFile
}

// ACPConfig is trusted, immutable host configuration, never model input.
// This experimental integration is not registered by default. File/command/
// subagent/background tasks are not authorized by a text profile or fs=false.
type ACPConfig struct {
	AgentPath            string
	Version              string
	VendorProfile        ACPVendorProfile
	Model                string
	MemberToolConfigPath string
	ToolNames            []string
	OpenCode             *ACPOpenCodeProfile
	GeminiContext        *ACPGeminiContextManifest
}

type acpAdapter struct{ config ACPConfig }

// NewACPAdapter does not probe the executable or read authentication. Empty
// MemberToolConfigPath allows capability sampling, not executor construction.
func NewACPAdapter(config ACPConfig) Adapter {
	config = cloneACPConfig(config)
	return acpAdapter{config: config}
}

func (a acpAdapter) Capabilities(p Provider) (AdapterCapabilities, error) {
	name := "gemini"
	if a.config.VendorProfile == ACPOpenCode119 {
		name = "opencode"
	}
	if p.ID == "" || p.Name != name || p.Path != a.config.AgentPath || p.Version != a.config.Version || p.Installation != Installed {
		return AdapterCapabilities{}, ErrAdapterConfiguration
	}
	if err := validateACPConfig(a.config); err != nil {
		return AdapterCapabilities{}, err
	}
	// Fixture evidence is implementation evidence, not native CLI acceptance.
	return AdapterCapabilities{PlatformTools: SupportUnknown, PermissionInteraction: SupportUnknown, Cancel: SupportUnknown, TerminalEvidence: SupportUnknown,
		NativeResume: SupportUnsupported, Steer: SupportUnsupported,
		Evidence: CapabilityEvidence{Source: BuiltinContractEvidence, ProviderID: p.ID, Name: p.Name, Path: p.Path, Version: p.Version, Protocol: ACPV1Protocol}}, nil
}

func (a acpAdapter) NewExecutor(p Provider, timeout time.Duration) (Executor, error) {
	if _, err := a.Capabilities(p); err != nil {
		return nil, err
	}
	return NewACPExecutor(a.config, timeout)
}
