import { api } from "./client";
import type { AccountProvider } from "./accounts";
import type { ID, Timestamp } from "./types";

export const routingPath = api + "/me/routing";

export interface ProviderFallback {
  provider_id: AccountProvider;
  account_id: ID;
  model: string;
  thinking_level: string;
}

export interface RoutingPolicy {
  member_id: ID;
  revision: number;
  auto_account: boolean;
  auto_provider: boolean;
  accounts: ID[];
  providers: ProviderFallback[];
}

export interface MemberRouting extends RoutingPolicy {
  name: string;
  channel: string;
  project: string;
  provider_id: string;
  model: string;
  account_id: ID;
  last_switch?: string;
  switched_at?: Timestamp;
}

export interface RoutingReport {
  items: MemberRouting[];
}
