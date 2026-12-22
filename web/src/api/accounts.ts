import { api } from "./client";
import type { DriverSpec, ID } from "./types";

export const accountsPath = api + "/me/accounts";

export function accountSpec(driver?: DriverSpec) {
  return driver?.capabilities?.accounts ? driver.account_spec : undefined;
}

export function providerName(providers: DriverSpec[] | undefined, id: string) {
  return providers?.find(p => p.id === id)?.display_name || id;
}

export interface ProviderAccount {
  assignments?: { owner_id: ID; kind: "member" | "profile"; name: string; channel?: string; fixed: boolean }[];
  id: ID;
  provider_id: string;
  label: string;
  priority: number;
  paused: boolean;
  default: boolean;
  revision: number;
  auth_revision: number;
  login_command: string;
  auth_present: boolean;
}
