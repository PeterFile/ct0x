import { api } from "./client";
import type { AccountProvider } from "./accounts";

export const quotasPath = api + "/me/quotas";

export interface QuotaWindow {
  key: string;
  minutes: number;
  used_percent: number;
  resets_at?: string;
}

export interface AccountQuota {
  provider_id: AccountProvider;
  account_id: string;
  auth_revision: number;
  default: boolean;
  paused: boolean;
  label?: string;
  status: "ok" | "unsupported" | "unknown" | "login";
  stale: boolean;
  checked_at?: string;
  updated_at?: string;
  plan?: string;
  windows?: QuotaWindow[];
  balance?: { amount: number; unit: string };
  extra_usage?: { used?: number; limit?: number; unit: string; used_percent?: number };
  ordinary_usage_allowed?: boolean;
}

export interface QuotaAlert {
  id: string;
  provider_id: AccountProvider;
  account_id: string;
  key: string;
  threshold: number;
  used_percent: number;
  resets_at?: string;
  created_at: string;
}

export interface QuotaReport {
  monitoring: boolean;
  threshold: number;
  items: AccountQuota[];
  alerts: QuotaAlert[];
}
