export const budgetsPath = "/api/v1/me/budgets";

export type BudgetScope = "workspace" | "project" | "member" | "task";

export interface BudgetLimit {
  scope: BudgetScope;
  target_id: string;
  limit_usd: number;
}

export interface BudgetUsage extends BudgetLimit {
  target_name?: string;
  actual_usd: number;
  estimated_usd: number;
  reserved_usd: number;
  remaining_usd: number;
}

export interface BudgetRate {
  provider_id: string;
  model: string;
  input_usd_per_million: number;
  output_usd_per_million: number;
  input_tokens: number;
  output_tokens: number;
}

export interface BudgetPending {
  turn_id: string;
  provider_id: string;
  model: string;
  reserved_usd: number;
  created_at: string;
}

export interface ModelSelection {
  member_id: string;
  provider_id: string;
  strategy: "quality" | "cost";
  options: { model: string; subscription?: boolean }[];
}

export interface BudgetReport {
  selections?: ModelSelection[];
  revision: number;
  limits: BudgetUsage[];
  rates: BudgetRate[];
  pending: BudgetPending[];
}

export interface BudgetTarget {
  id: string;
  name: string;
  project_name?: string;
  channel_name?: string;
}
