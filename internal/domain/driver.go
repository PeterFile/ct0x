package domain

import "slices"

type DriverSpec struct {
	ID                   string             `json:"id"`
	DisplayName          string             `json:"display_name"`
	Transport            string             `json:"transport"`
	Capabilities         DriverCapabilities `json:"capabilities"`
	AccountSpec          *AccountSpec       `json:"account_spec,omitempty"`
	NativeSkillDir       string             `json:"native_skill_dir,omitempty"`
	SearchAliases        []string           `json:"search_aliases,omitempty"`
	ProtectedHomeEnvVars []string           `json:"protected_home_env_vars,omitempty"`
}

type DriverCapabilities struct {
	Resume             bool `json:"resume"`
	Compact            bool `json:"compact"`
	Steer              bool `json:"steer"`
	Accounts           bool `json:"accounts"`
	Quota              bool `json:"quota"`
	SubscriptionModels bool `json:"subscription_models"`
	MCPToolRoute       bool `json:"mcp_tool_route"`
	MachineModel       bool `json:"machine_model"`
	Terminal           bool `json:"terminal"`
	ConnectionConfig   bool `json:"connection_config"`
	BinarySelection    bool `json:"binary_selection"`
	Workspace          bool `json:"workspace"`
	Network            bool `json:"network"`
	Direct             bool `json:"direct"`
	GatedLaunch        bool `json:"gated_launch"`
	OrdinaryKernel     bool `json:"ordinary_kernel"`
}

type AccountSpec struct {
	HomeEnvVar           string `json:"home_env_var"`
	CredentialFile       string `json:"credential_file"`
	LoginCommandTemplate string `json:"login_command_template"`
	LoginHint            string `json:"login_hint,omitempty"`
	SystemCredentials    bool   `json:"system_credentials,omitempty"`
}

func (s DriverSpec) Clone() DriverSpec {
	s.ProtectedHomeEnvVars = slices.Clone(s.ProtectedHomeEnvVars)
	s.SearchAliases = slices.Clone(s.SearchAliases)
	if s.AccountSpec != nil {
		a := *s.AccountSpec
		s.AccountSpec = &a
	}
	return s
}

type DriverCatalog interface {
	Spec(string) (DriverSpec, bool)
	Specs() []DriverSpec
}
