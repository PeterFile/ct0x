import type { ID, Page, PageQuery, Scope, Timestamp } from "./types";

export type UsageDimension = "project" | "channel" | "task" | "member" | "account" | "model" | "session";

export type UsageQuery = PageQuery & Partial<Scope> & {
  task_id?: ID;
  member_id?: ID;
  account_id?: ID;
  session_id?: ID;
  run_id?: ID;
  model?: string;
  from?: string;
  to?: string;
};

export interface UsageTokens {
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
}

export function totalTokens(value: UsageTokens) {
  return value.input + value.output + value.cache_read + value.cache_write;
}

export type UsageCall = UsageTokens & {
  time: Timestamp;
  cache_write_unknown?: boolean;
  model: string;
} & ({ cost_basis: "unknown"; cost_usd?: never } |
  { cost_basis: "actual" | "estimated" | "subscription"; cost_usd: number });

export type UsageRow = UsageCall & Scope & {
  id: string;
  direct_chat_id?: ID;
  bot_id?: ID;
  kind: "call" | "turn" | "compaction";
  project_name: string;
  channel_name: string;
  task_id?: ID;
  task_title?: string;
  member_id: ID;
  member_name: string;
  session_id: ID;
  run_id?: ID;
  message_id?: ID;
  reply_message_id?: ID;
  provider_id: string;
  account_id?: ID;
  account_name?: string;
};

export interface UsageTotals extends UsageTokens {
  incomplete?: boolean;
  calls: number;
  aggregates: number;
  unknown_costs: number;
  unknown_cache_writes: number;
  actual_costs: number;
  estimated_costs: number;
  subscription_costs: number;
  actual_usd: number;
  estimated_usd: number;
  subscription_usd: number;
  turn_costs?: {
    applied: number;
    covered_calls?: number;
    partial: number;
    conflicts: number;
    actual_usd: number;
    estimated_usd: number;
    subscription_usd: number;
  };
}

export interface UsageShare extends UsageTotals {
  provider_id?: string;
  provider_name?: string;
  model?: string;
  id: string;
  name: string;
  project_id?: ID;
  project_name?: string;
  channel_name?: string;
  member_name?: string;
}

export interface UsageReport extends Page<UsageRow> {
  totals: UsageTotals;
  days: (UsageTotals & { date: string })[] | null;
  rankings: Partial<Record<UsageDimension, UsageShare[]>>;
}

export type UsageSummaryQuery = Pick<UsageQuery, "account_id" | "member_id" | "from" | "to"> & {
  timezone: string;
} & ({ summary: "model"; model?: string; provider_id?: string } | { summary: "agent"; agent_id?: string });

export interface UsageSummaryReport {
  totals: UsageTotals & { completed_tasks?: number };
  days: NonNullable<UsageReport["days"]>;
  rankings: {
    account: UsageShare[];
    member?: UsageShare[];
    model?: UsageShare[];
    agent?: UsageShare[];
  };
}
