import type { ProviderStatus } from "../api/types";

export const providerStatus: ProviderStatus = {
  id: "local", display_name: "本机助手", transport: "acp", install: "missing", account: "unknown", connectivity: "unchecked",
  trust: "trusted_local", mcp_tool_route: false, checked_at: "2026-12-20T11:24:00Z",
  capabilities: {
    resume: false, compact: false, steer: false, accounts: false, quota: false, subscription_models: false,
    mcp_tool_route: false, machine_model: false, terminal: false, connection_config: false, binary_selection: false,
    workspace: false, network: false, direct: false, gated_launch: false, ordinary_kernel: false,
  },
  observed_capabilities: {
    resume: false, append_input: false, mcp: false, compact: false, usage: false, sandbox: false, prompt_cache_key: false,
  },
};
