import { api } from "./client";
import type { ID } from "./types";

export const accountsPath = api + "/me/accounts";
export const accountProviders = { codex: "Codex", claude: "Claude Code", pi: "Pi" } as const;
export type AccountProvider = keyof typeof accountProviders;

export interface ProviderAccount {
  assignments?: { owner_id: ID; kind: "member" | "profile"; name: string; channel?: string; fixed: boolean }[];
  id: ID;
  provider_id: AccountProvider;
  label: string;
  priority: number;
  paused: boolean;
  default: boolean;
  revision: number;
  auth_revision: number;
  login_command: string;
  auth_present: boolean;
}
