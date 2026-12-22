import type { ProviderStatus } from "../api/types";
import { providerStatus } from "./provider";

export function accountDriver(id: string, name: string, hint?: string): ProviderStatus {
  return {
    ...providerStatus, id, display_name: name, install: "installed",
    capabilities: { ...providerStatus.capabilities, accounts: true },
    account_spec: { home_env_var: "FIXTURE_HOME", credential_file: "session.local", login_command_template: "fixture login", login_hint: hint },
  };
}
