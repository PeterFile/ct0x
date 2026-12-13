import type { AgentRun, RunState, Scope } from "../../api/types";

interface Tokens {
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
}

const prices = { actual: "实报", estimated: "估算", subscription: "订阅等价" };
type Basis = keyof typeof prices;

export type UsageCall = Tokens & {
  time: string;
  model: string;
  cache_write_unknown?: boolean;
} & ({ cost_basis: "unknown"; cost_usd?: never } | { cost_basis: Basis; cost_usd: number });

export interface TraceStats {
  usage: Tokens & Record<`${Basis}_usd`, number> & Partial<Record<`${Basis}_costs`, number>> & {
    calls: number;
    aggregates: number;
    unknown_costs: number;
    unknown_cache_writes: number;
  };
  tool_calls: number;
  failed_tools: number;
  failed_runs: number;
  incomplete_usage_runs: number;
  incomplete_tool_runs: number;
  elapsed_ms?: number;
}

export interface MeasuredRun {
  id: string;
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
  return model && model.length <= 128 && /^[a-z0-9][a-z0-9_.+-]*([:/][a-z0-9][a-z0-9_.+-]*)*$/i.test(model) ? model : "未知模型";
}

export function tokenCount(value: number) {
  return Number.isSafeInteger(value) && value >= 0 ? value.toLocaleString("zh-CN") : "未知";
}

export function totalTokens(value: Tokens) {
  return tokenCount(value.input + value.output + value.cache_read + value.cache_write);
}

function amount(basis: Basis, price: number) {
  return Object.hasOwn(prices, basis) && Number.isFinite(price) && price >= 0 ? prices[basis] + " $" + price : "未知";
}

export function callCost(call: UsageCall) {
  return call.cost_basis === "unknown" ? "未知" : amount(call.cost_basis, call.cost_usd);
}

function recorded(value: number, incomplete: boolean) {
  if (!incomplete) return tokenCount(value);
  return value > 0 ? "≥ " + tokenCount(value) : "未知";
}

export function modelMetrics(stats: TraceStats, calls: UsageCall[], elapsed: string, label = "耗时") {
  const { usage } = stats;
  const known = usage.calls + usage.aggregates > 0;
  const incomplete = stats.incomplete_usage_runs > 0;
  const costs: string[] = [];
  if (known) {
    for (const basis of Object.keys(prices) as Basis[]) {
      const value = usage[`${basis}_usd`];
      if (value > 0 || usage[`${basis}_costs`] || calls.some(c => c.cost_basis === basis && c.cost_usd === 0)) {
        costs.push(amount(basis, value));
      }
    }
    if (usage.unknown_costs) costs.push("未知 " + tokenCount(usage.unknown_costs) + " 条");
    if (!costs.length && !usage.unknown_costs) costs.push("$0");
  }
  return {
    stats,
    metrics: [
      [label, elapsed],
      ["Token", known ? totalTokens(usage) : "未知"],
      ["输入", known ? tokenCount(usage.input) : "未知"],
      ["输出", known ? tokenCount(usage.output) : "未知"],
      ["缓存读取", known ? tokenCount(usage.cache_read) : "未知"],
      ["缓存写入", known ? recorded(usage.cache_write, usage.unknown_cache_writes > 0) : "未知"],
      ["模型调用", usage.calls ? recorded(usage.calls, incomplete || usage.aggregates > 0) : "未知"],
      ["工具调用", recorded(stats.tool_calls, stats.incomplete_tool_runs > 0)],
    ],
    costs: costs.length ? costs : ["未知"],
    failedTools: recorded(stats.failed_tools, stats.incomplete_tool_runs > 0),
    failedRuns: tokenCount(stats.failed_runs),
  };
}
