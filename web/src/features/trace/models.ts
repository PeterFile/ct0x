import { getLocale } from "../../i18n";
import { t } from "../../i18n/ui";
import type { AgentRun, RunState, Scope } from "../../api/types";
import { totalTokens as tokenSum, type UsageCall, type UsageTokens, type UsageTotals } from "../../api/usage";
import { money, turnCostNotes } from "../usage/costs";

const prices = { actual: "实报", estimated: "估算", subscription: "订阅等价" } as const;
type Basis = keyof typeof prices;

export interface TraceStats {
  usage: UsageTotals;
  tool_calls: number;
  failed_tools: number;
  failed_runs: number;
  incomplete_usage_runs: number;
  incomplete_tool_runs: number;
  elapsed_ms?: number;
}

export interface MeasuredRun {
  id: string;
  message_id?: string;
  reply_message_id?: string;
  member_id: string;
  task_id?: string;
  model?: string;
  usage_calls?: UsageCall[];
  usage_calls_cropped?: boolean;
  stats: TraceStats;
}

export interface TraceRun extends MeasuredRun {
  member_name: string;
  state: RunState;
  created_at: string;
  accepted_at?: string;
  finished_at?: string;
}

type TraceLink = {
  kind: "delegation" | "report" | "question" | "retry" | "discussion" | "resume";
  from_run_id: string;
  to_run_id?: string;
  source_id: string;
  state: string;
  created_at: string;
  finished_at?: string;
};

export interface RunTrace extends Scope {
  run_id: string;
  task_id?: string;
  runs: TraceRun[];
  links: TraceLink[];
  stats: TraceStats;
  partial?: boolean;
}

export function matchesRun(graph: RunTrace, entry: TraceRun, run: AgentRun) {
  return graph.project_id === run.project_id && graph.channel_id === run.channel_id && entry.id === run.id &&
    entry.member_id === run.member_id && entry.task_id === run.task_id && !!entry.stats?.usage;
}

export function measuredRun(run: AgentRun, graph?: RunTrace) {
  if (!graph || graph.run_id !== run.id || graph.task_id !== run.task_id || !Array.isArray(graph.runs)) return;
  const entry = graph.runs.find(item => item.id === run.id);
  if (entry && matchesRun(graph, entry, run)) return entry;
}

export function hasRelations(graph?: RunTrace) {
  return graph && graph.stats?.usage && Array.isArray(graph.links) && (graph.runs.length > 1 || graph.links.length > 0);
}

export function publicModel(model?: string) {
  return model && model.length <= 128 && /^[a-z0-9][a-z0-9_.+-]*([:/][a-z0-9][a-z0-9_.+-]*)*$/i.test(model) ? model : t("未知模型");
}

export function tokenCount(value: number) {
  return Number.isSafeInteger(value) && value >= 0 ? value.toLocaleString(getLocale()) : t("未知");
}

export function totalTokens(value: UsageTokens) {
  const parts = [value.input, value.output, value.cache_read, value.cache_write];
  return parts.every(part => Number.isSafeInteger(part) && part >= 0) ? tokenCount(tokenSum(value)) : t("未知");
}

function amount(basis: Basis, price: number) {
  return Object.hasOwn(prices, basis) && Number.isFinite(price) && price >= 0 ? t(prices[basis]) + " " + money(price) : t("未知");
}

export function callCost(call: UsageCall) {
  return call.cost_basis === "unknown" ? t("未知") : amount(call.cost_basis, call.cost_usd);
}

function recorded(value: number, incomplete: boolean) {
  if (!incomplete) return tokenCount(value);
  return value > 0 && Number.isSafeInteger(value) ? "≥ " + tokenCount(value) : t("未知");
}

export function modelMetrics(stats: TraceStats) {
  const { usage } = stats;
  const known = usage.calls + usage.aggregates > 0;
  const incomplete = stats.incomplete_usage_runs > 0;
  const costs: string[] = [];
  if (known) {
    for (const basis of Object.keys(prices) as Basis[]) {
      const value = usage[`${basis}_usd`];
      if (value > 0 || usage[`${basis}_costs`]) {
        costs.push(amount(basis, value));
      }
    }
    if (usage.unknown_costs) costs.push(t("未知 {0} 条", tokenCount(usage.unknown_costs)));
  }
  return {
    stats,
    total: known ? totalTokens(usage) : t("未知"),
    input: known ? tokenCount(usage.input) : t("未知"),
    output: known ? tokenCount(usage.output) : t("未知"),
    read: known ? tokenCount(usage.cache_read) : t("未知"),
    write: known ? recorded(usage.cache_write, usage.unknown_cache_writes > 0) : t("未知"),
    calls: usage.calls ? recorded(usage.calls, incomplete || usage.aggregates > 0) : t("未知"),
    tools: recorded(stats.tool_calls, stats.incomplete_tool_runs > 0),
    costs: costs.length ? costs : [t("未知")],
    notes: turnCostNotes(usage.turn_costs),
    failedTools: recorded(stats.failed_tools, stats.incomplete_tool_runs > 0),
    failedRuns: tokenCount(stats.failed_runs),
  };
}
