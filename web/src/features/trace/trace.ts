import { byLocale, getLocale } from "../../i18n";
import { t } from "../../i18n/ui";
import { publicTool, type LiveTool } from "../../api/liveActivity";
import type { AgentRun, ExecutionReceipt } from "../../api/types";
import { totalTokens as usageTokenSum, type UsageCall, type UsageTotals } from "../../api/usage";
import { statusTone, type StatusTone } from "../../ui/format";
import { toolAction } from "../toolAction";
import { runStates } from "../operations/tasks";
import { modelMetrics, type MeasuredRun, type RunTrace } from "./models";

const waitPhases = {
  awaiting_receipt: "等待回执",
  checking_receipt: "核对回执",
} as const;
const states = { pending: "等待执行", running: "进行中", succeeded: "操作成功", failed: "操作失败" } as const;

export type TraceStepIcon = "thinking" | "text" | "wait" | "handoff" | "run" | "result" | LiveTool["kind"];

export type TraceStep = {
  id: string;
  kind: "wait" | "tool" | "result" | "run" | "handoff" | "model";
  icon: TraceStepIcon;
  memberID?: string;
  ordinal?: string;
  recordedMS?: number;
  targets?: { id: string; label: string; ordinal: string }[];
  name: string;
  state: string;
  badge?: string;
  tone?: StatusTone;
  error?: string;
  start?: number;
  end?: number;
  failed?: boolean;
  point?: boolean;
};

const number = byLocale(locale => new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }));

function timestamp(value?: string) {
  const time = value ? Date.parse(value) : NaN;
  return Number.isFinite(time) && new Date(time).getUTCFullYear() > 1 ? time : undefined;
}

function elapsed(start?: number, end?: number) {
  if (start !== undefined && end !== undefined && end >= start) return end - start;
}

export function duration(ms: number) {
  if (ms > 0 && ms < 1000) return t("{0} 毫秒", number().format(ms));
  return t("{0} 秒", number().format(ms / 1000));
}

const prices = { provider_reported: "actual", cli_estimate: "estimated", rate_estimate: "estimated", subscription_equivalent: "subscription" } as const;
const basisLabels = { actual: "实报", estimated: "估算", subscription: "订阅等价" } as const;

export type TraceReplayCost = {
  basis: keyof typeof basisLabels;
  currency: string;
  amount: number;
  decimals: number;
};

export type TraceReplayCall = {
  at: number;
  tokens: number;
  cacheRead: number;
  costBasis: UsageCall["cost_basis"];
  costUSD?: number;
};

export type TraceReplaySource = {
  totalTokens?: number;
  cacheRead?: number;
  calls?: number;
  callsLowerBound?: boolean;
  tools?: number;
  toolsLowerBound?: boolean;
  costs?: TraceReplayCost[];
  unknownCosts?: number;
  callEvents?: TraceReplayCall[];
};

export type TraceReplayMetrics = {
  elapsed: number;
  costs?: string[];
  total?: string;
  read?: string;
  calls?: string;
  tools?: string;
  errors: number;
  members?: number;
};

function decimalPlaces(value: string | number) {
  const text = typeof value === "number" ? value.toFixed(8).replace(/0+$/, "").replace(/\.$/, "") : value;
  const dot = text.indexOf(".");
  return Math.min(8, Math.max(2, dot === -1 ? 2 : text.length - dot - 1));
}

function formatReplayCost(cost: TraceReplayCost, progress: number) {
  const prefix = t(basisLabels[cost.basis]);
  const scaled = Math.max(0, cost.amount * progress);
  const symbol = cost.currency === "USD" ? "$" : cost.currency + " ";
  if (scaled > 0 && scaled < 1e-8) return `${prefix} < ${symbol}0.00000001`;
  const formatted = new Intl.NumberFormat(getLocale(), {
    minimumFractionDigits: Math.min(2, cost.decimals),
    maximumFractionDigits: cost.decimals,
  }).format(scaled);
  return `${prefix} ${symbol}${formatted}`;
}

function usageTotalsReplayCosts(usage: UsageTotals): TraceReplayCost[] {
  const items: TraceReplayCost[] = [];
  for (const basis of Object.keys(basisLabels) as (keyof typeof basisLabels)[]) {
    const value = usage[`${basis}_usd`];
    if ((value > 0 || usage[`${basis}_costs`]) && Number.isFinite(value) && value >= 0) {
      items.push({ basis, currency: "USD", amount: value, decimals: decimalPlaces(value) });
    }
  }
  return items;
}

function usageCallEvents(calls?: UsageCall[]): TraceReplayCall[] | undefined {
  if (!calls?.length) return undefined;
  const items: TraceReplayCall[] = [];
  for (const call of calls) {
    const at = timestamp(call.time);
    const parts = [call.input, call.output, call.cache_read, call.cache_write];
    if (at === undefined || !parts.every(count)) return undefined;
    items.push({
      at,
      tokens: usageTokenSum(call),
      cacheRead: call.cache_read,
      costBasis: call.cost_basis,
      costUSD: call.cost_usd !== undefined && Number.isFinite(call.cost_usd) && call.cost_usd >= 0 ? call.cost_usd : undefined,
    });
  }
  return items.sort((a, b) => a.at - b.at);
}

function statsReplaySource(stats: NonNullable<ReturnType<typeof modelMetrics>["stats"]>, calls?: UsageCall[], cropped?: boolean): TraceReplaySource {
  const { usage } = stats;
  const known = usage.calls + usage.aggregates > 0;
  const incompleteUsage = stats.incomplete_usage_runs > 0;
  const incompleteTools = stats.incomplete_tool_runs > 0;
  const tokenParts = [usage.input, usage.output, usage.cache_read, usage.cache_write];
  const validTokens = known && tokenParts.every(count);
  const costs = known ? usageTotalsReplayCosts(usage) : undefined;
  const events = !cropped && !usage.aggregates && !incompleteUsage && !usage.turn_costs?.applied ? usageCallEvents(calls) : undefined;
  return {
    totalTokens: validTokens ? usageTokenSum(usage) : undefined,
    cacheRead: known && count(usage.cache_read) ? usage.cache_read : undefined,
    calls: usage.calls > 0 && count(usage.calls) ? usage.calls : undefined,
    callsLowerBound: incompleteUsage || usage.aggregates > 0,
    tools: count(stats.tool_calls) && (!incompleteTools || stats.tool_calls > 0) ? stats.tool_calls : undefined,
    toolsLowerBound: incompleteTools,
    costs: costs?.length ? costs : undefined,
    unknownCosts: known && count(usage.unknown_costs) && usage.unknown_costs > 0 ? usage.unknown_costs : undefined,
    callEvents: events,
  };
}

function receiptReplaySource(run: AgentRun, executed: number, truncated?: boolean): TraceReplaySource {
  const receipt = run.receipt;
  const accounting = receipt?.accounting;
  const usage = accounting?.usage ?? receipt?.usage;
  const tokens = usage && usage.input_tokens + usage.output_tokens;
  const valid = usage && count(usage.input_tokens) && count(usage.cache_read_tokens) && count(usage.output_tokens) &&
    usage.cache_read_tokens <= usage.input_tokens && count(tokens);
  const cost = accounting?.cost;
  const validCost = cost && Object.hasOwn(prices, cost.basis) && /^\d+(\.\d+)?$/.test(cost.amount) && /^[A-Z]{3}$/.test(cost.currency);
  return {
    totalTokens: valid ? tokens : undefined,
    cacheRead: valid ? usage.cache_read_tokens : undefined,
    calls: receipt?.first_call_usage ? 1 : undefined,
    callsLowerBound: !!receipt?.first_call_usage,
    tools: !truncated || executed > 0 ? executed : undefined,
    toolsLowerBound: !!truncated,
    costs: validCost ? [{
      basis: prices[cost.basis],
      currency: cost.currency,
      amount: Number(cost.amount),
      decimals: decimalPlaces(cost.amount),
    }] : undefined,
  };
}

export function projectReplayMetrics(
  trace: ReturnType<typeof runTrace> | ReturnType<typeof collaborationTrace>,
  activeReplay: number,
  replaySpan: number,
  projected: { row: ReturnType<typeof runTrace>["rows"][number]; running: boolean; failed: boolean }[],
  overview: boolean,
): TraceReplayMetrics {
  const replayNow = trace.from + activeReplay;
  const source = trace.replaySource;
  const primaryRows = trace.rows.filter(row => (row.kind === "model" || row.kind === "run") && row.start !== undefined && (row.interval ?? 0) > 0);
  const timedRows = primaryRows.length ? primaryRows : trace.rows.filter(row => row.start !== undefined && (row.interval ?? 0) > 0);
  const totalTimed = timedRows.reduce((sum, row) => sum + (row.interval ?? 0), 0);
  const doneTimed = timedRows.reduce((sum, row) => sum + Math.min(row.interval ?? 0, Math.max(0, replayNow - (row.start ?? replayNow))), 0);
  const progress = replaySpan > 0 ? (totalTimed > 0 ? doneTimed / totalTimed : Math.min(1, Math.max(0, activeReplay / replaySpan))) : 0;

  let total: string | undefined;
  let read: string | undefined;
  let calls: string | undefined;
  let costs: string[] | undefined;

  if (source.callEvents?.length && activeReplay >= 0) {
    let tokenSum = 0;
    let readSum = 0;
    let callCount = 0;
    const costByBasis: Record<"actual" | "estimated" | "subscription", number> = { actual: 0, estimated: 0, subscription: 0 };
    let unknownSeen = 0;
    let prevTime = trace.from;
    for (const event of source.callEvents) {
      if (event.at <= replayNow && activeReplay > 0) {
        tokenSum += event.tokens;
        readSum += event.cacheRead;
        callCount += 1;
        if (event.costBasis === "unknown") unknownSeen += 1;
        else if (event.costUSD !== undefined) costByBasis[event.costBasis] += event.costUSD;
      } else if (replayNow > prevTime && event.at > prevTime) {
        const frac = Math.min(1, Math.max(0, (replayNow - prevTime) / (event.at - prevTime)));
        tokenSum += event.tokens * frac;
        readSum += event.cacheRead * frac;
        if (event.costBasis !== "unknown" && event.costUSD !== undefined) {
          costByBasis[event.costBasis] += event.costUSD * frac;
        }
        break;
      } else {
        break;
      }
      prevTime = event.at;
    }
    if (source.totalTokens !== undefined) total = Math.round(tokenSum).toLocaleString(getLocale());
    if (source.cacheRead !== undefined) read = Math.round(readSum).toLocaleString(getLocale());
    if (source.calls !== undefined) calls = callCount.toLocaleString(getLocale());
    if (source.costs?.length || source.unknownCosts) {
      const nextCosts: string[] = [];
      for (const item of source.costs ?? []) {
        const ratio = item.amount > 0 ? Math.min(1, costByBasis[item.basis] / item.amount) : 1;
        nextCosts.push(formatReplayCost(item, ratio));
      }
      if (unknownSeen > 0) nextCosts.push(t("未知 {0} 条", unknownSeen.toLocaleString(getLocale())));
      else if (!nextCosts.length && source.unknownCosts) nextCosts.push(t("未知 {0} 条", 0));
      if (nextCosts.length) costs = nextCosts;
    }
  } else {
    if (source.totalTokens !== undefined) total = Math.round(source.totalTokens * progress).toLocaleString(getLocale());
    if (source.cacheRead !== undefined) read = Math.round(source.cacheRead * progress).toLocaleString(getLocale());
    if (source.calls !== undefined) {
      const countNow = activeReplay <= 0 ? 0 : Math.min(source.calls, Math.max(progress > 0 ? 1 : 0, Math.round(source.calls * progress)));
      calls = source.callsLowerBound && countNow > 0 ? "≥ " + countNow.toLocaleString(getLocale()) : countNow.toLocaleString(getLocale());
    }
    if (source.costs?.length) {
      costs = source.costs.map(item => formatReplayCost(item, progress));
      if (source.unknownCosts) costs.push(t("未知 {0} 条", source.unknownCosts.toLocaleString(getLocale())));
    }
  }

  let tools: string | undefined;
  if (!overview) {
    tools = projected.filter(item => item.row.kind === "tool").length.toLocaleString(getLocale());
  } else if (source.tools !== undefined) {
    const countNow = activeReplay <= 0 ? 0 : Math.round(source.tools * progress);
    tools = source.toolsLowerBound && countNow > 0 ? "≥ " + countNow.toLocaleString(getLocale()) : countNow.toLocaleString(getLocale());
  }

  const members = overview
    ? new Set(projected.filter(item => item.row.kind === "run" && item.row.memberID).map(item => item.row.memberID)).size
    : undefined;

  return {
    elapsed: Math.round(activeReplay),
    costs,
    total,
    read,
    calls,
    tools,
    errors: projected.filter(item => item.failed).length,
    members,
  };
}

function costLabel(cost: NonNullable<ExecutionReceipt["accounting"]>["cost"]) {
  if (!cost || !Object.hasOwn(prices, cost.basis) || !/^\d+(\.\d+)?$/.test(cost.amount) || !/^[A-Z]{3}$/.test(cost.currency)) return t("未知");
  return t(basisLabels[prices[cost.basis]]) + " " + (cost.currency === "USD" ? "$" : cost.currency + " ") + cost.amount;
}

function count(value?: number): value is number {
  return value !== undefined && Number.isSafeInteger(value) && value >= 0;
}

function cleanThinkingSummary(value?: string) {
  if (typeof value !== "string") return;
  const cleaned = value.replace(/[\r\n\t]+/g, " ").replace(/\p{Cc}+/gu, "").trim();
  if (!cleaned) return;
  const runes = Array.from(cleaned);
  return runes.length > 160 ? runes.slice(0, 160).join("").trimEnd() : cleaned;
}

function toolTitle(tool: LiveTool) {
  const action = toolAction(tool);
  if (tool.source === "platform" || tool.operation) {
    const extra = tool.detail || tool.summary;
    return extra && extra !== action.name ? `${action.name} ${extra}` : action.name;
  }
  if (tool.kind === "command") {
    if (tool.detail) return tool.detail;
    if (tool.summary && tool.summary !== action.name) return `${action.name} ${tool.summary}`;
    return action.name;
  }
  if (tool.kind === "connector") {
    if (tool.detail) return tool.detail;
    if (tool.name || tool.summary) {
      const base = tool.name || t("连接器");
      return tool.summary && tool.summary !== base ? `${base} ${tool.summary}` : base;
    }
    return t("调用连接器");
  }
  const extra = tool.detail || tool.summary;
  return extra && extra !== action.name ? `${action.name} ${extra}` : action.name;
}

function timeline(steps: TraceStep[], created?: number, finished?: number) {
  const rows = steps.map(step => {
    const interval = elapsed(step.start, step.end);
    return { ...step, at: step.start ?? step.end, interval, elapsed: step.recordedMS ?? interval };
  }).sort((a, b) => (a.at ?? Infinity) - (b.at ?? Infinity));
  const times = [created, finished, ...rows.flatMap(row => [row.start, row.end])].filter((t): t is number => t !== undefined);
  const from = times.length ? Math.min(...times) : 0;
  const span = times.length ? Math.max(...times) - from : 0;
  const canReplay = span > 0 && rows.some(row => row.end !== undefined);
  const errors = rows.filter(row => row.failed);
  const longest = rows.reduce<typeof rows[number] | undefined>((best, row) =>
    (row.elapsed ?? 0) > (best?.elapsed ?? 0) ? row : best, undefined);

  return { from, span, rows, errors, longest, canReplay };
}

export function runTrace(run: AgentRun, measurement?: MeasuredRun) {
  const receipt = run.receipt;
  const tools = receipt?.tools ?? run.active_tools ?? [];
  const steps: TraceStep[] = [];
  for (const phase of receipt?.phases ?? run.active_phases ?? []) {
    if (phase.phase === "working") continue;
    const start = timestamp(phase.started_at);
    const end = timestamp(phase.finished_at);
    const state = end === undefined ? t("未见终点") : t("已结束");
    if (phase.phase === "thinking") {
      steps.push({
        id: "phase-" + phase.sequence,
        kind: "model",
        icon: "thinking",
        name: cleanThinkingSummary(phase.summary) || t("思考"),
        state,
        start,
        end,
      });
    } else if (phase.phase === "responding") {
      steps.push({
        id: "phase-" + phase.sequence,
        kind: "model",
        icon: "text",
        name: t("回答"),
        state,
        start,
        end,
      });
    } else if (phase.phase === "awaiting_receipt" || phase.phase === "checking_receipt") {
      steps.push({
        id: "phase-" + phase.sequence,
        kind: "wait",
        icon: "wait",
        name: t(waitPhases[phase.phase]),
        state,
        start,
        end,
      });
    }
  }
  for (const raw of tools) {
    const tool = publicTool(raw);
    const start = timestamp(raw.started_at);
    const pending = timestamp(raw.pending_at);
    const end = timestamp(raw.finished_at);
    const failed = tool.state === "failed";
    const state = raw.uncertain ? t("结果待核对") : t(states[tool.state]);
    steps.push({
      id: "tool-" + tool.index,
      kind: tool.state === "pending" ? "wait" : "tool",
      icon: tool.kind,
      name: toolTitle(tool),
      state,
      badge: failed ? t("失败") : raw.uncertain ? t("待核对") : tool.state === "succeeded" ? undefined : state,
      tone: failed ? "danger" : raw.uncertain || tool.state === "pending" ? "warning" : "brand",
      start: tool.state === "pending" ? pending : start,
      end,
      failed,
      error: failed ? tool.error : undefined,
    });
  }
  if (steps.length && (run.state === "failed" || run.state === "failed_reconciled") && !steps.some(s => s.failed)) {
    steps.push({
      id: "failure",
      kind: "result",
      icon: "result",
      name: t("运行失败"),
      state: t("失败"),
      end: timestamp(receipt?.finished_at),
      point: true,
      failed: true,
    });
  }
  const created = timestamp(run.created_at);
  const finished = receipt?.state === "unknown" ? undefined : timestamp(receipt?.finished_at);
  const total = measurement ? measurement.stats.elapsed_ms : elapsed(created, finished);
  const trace = timeline(steps, created, finished);
  const accounting = receipt?.accounting;
  const usage = accounting?.usage ?? receipt?.usage;
  const truncated = receipt?.tools_cropped || run.active_tools_cropped;
  const tokens = usage && usage.input_tokens + usage.output_tokens;
  const write = accounting?.cache_write_tokens;
  const valid = usage && count(usage.input_tokens) && count(usage.cache_read_tokens) && count(usage.output_tokens) &&
    usage.cache_read_tokens <= usage.input_tokens && count(tokens);
  const time = count(total) ? duration(total) : t("未知");
  const separate = valid && count(write) && write <= usage.input_tokens - usage.cache_read_tokens;
  const executed = tools.filter(tool => tool.state !== "pending").length;
  const counts = measurement ? modelMetrics(measurement.stats) : {
    stats: undefined,
    total: valid ? number().format(tokens) : t("未知"),
    input: valid ? number().format(usage.input_tokens - usage.cache_read_tokens - (separate ? write : 0)) : t("未知"),
    output: valid ? number().format(usage.output_tokens) : t("未知"),
    read: valid ? number().format(usage.cache_read_tokens) : t("未知"),
    write: separate ? number().format(write) : t("未知"),
    calls: receipt?.first_call_usage ? "≥ 1" : t("未知"),
    tools: truncated ? executed ? "≥ " + number().format(executed) : t("未知") : number().format(executed),
    costs: [costLabel(accounting?.cost)], notes: [],
  };
  const replaySource = measurement
    ? statsReplaySource(measurement.stats, measurement.usage_calls, measurement.usage_calls_cropped)
    : receiptReplaySource(run, executed, truncated);
  const partial = truncated || receipt?.phases_cropped || run.active_phases_cropped || run.activity_next_cursor ||
    (measurement ? measurement.stats.incomplete_usage_runs > 0 || measurement.stats.incomplete_tool_runs > 0 : accounting?.complete === false);
  return { ...trace, time, counts, replaySource, partial, measurement, clock: count(total) ? total : trace.span,
    observed: !count(total) && trace.span > 0 };
}

const links = {
  delegation: "委派", report: "交回", question: "等待回答", retry: "重试", discussion: "讨论接力", resume: "汇总续办",
} as const;
const status = new Map(Object.entries({
  pending: "等待重试", claimed: "已认领", delivered: "已交回", active: "已委派", reported: "已汇报", suppressed: "已中止",
  open: "待回答", answered: "已回答", expired: "已过期", withdrawn: "已撤回",
} as const));

export function collaborationTrace(graph: RunTrace) {
  const choices = graph.runs.map((run, index) => {
    const ordinal = t(" 第 {0} 轮", index + 1);
    return { id: run.id, label: (run.member_name || t("成员不可见")) + ordinal, ordinal };
  });
  const byID = new Map(choices.map(choice => [choice.id, choice]));
  const members = new Set(graph.runs.map(run => run.member_id));
  const steps: TraceStep[] = graph.runs.map((entry, index) => {
    const target = choices[index];
    const failed = entry.state === "failed" || entry.state === "failed_reconciled";
    const toolError = entry.stats.failed_tools > 0;
    const state = toolError && !failed ? t("{0} 有工具失败", runStates[entry.state]) : runStates[entry.state];
    const recordedMS = entry.state !== "unknown" && count(entry.stats?.elapsed_ms) ? entry.stats.elapsed_ms : undefined;
    return {
      id: "run-" + entry.id, kind: "run", icon: "run", memberID: entry.member_id, name: target.label, ordinal: target.ordinal, targets: [target],
      state, badge: state,
      tone: failed || toolError ? "danger" : statusTone(entry.state),
      failed: failed || toolError,
      start: timestamp(entry.created_at), end: recordedMS === undefined ? undefined : timestamp(entry.finished_at), recordedMS,
    };
  });
  for (const link of graph.links) {
    const source = byID.get(link.from_run_id);
    const target = link.to_run_id ? byID.get(link.to_run_id) : undefined;
    if (!source || !Object.hasOwn(links, link.kind)) continue;
    const waiting = link.kind === "question" || link.kind === "retry";
    const shown = link.kind === "question" ? source : target ?? source;
    const unclaimed = link.kind === "delegation" && !target && link.state === "active";
    const state = unclaimed ? t("未见认领") : t(status.get(link.state) ?? "状态未知");
    steps.push({
      id: link.kind + "-" + link.source_id, kind: waiting ? "wait" : "handoff", icon: waiting ? "wait" : "handoff",
      name: t(links[link.kind]) + " " + shown.label,
      ordinal: shown.ordinal,
      state, badge: state,
      tone: unclaimed || link.state === "pending" || !status.has(link.state) ? "warning" : "neutral",
      targets: target ? [source, target] : [source],
      start: timestamp(link.created_at), end: timestamp(link.finished_at),
    });
  }
  const trace = timeline(steps);
  const stats = graph.stats;
  const total = !graph.partial && count(stats?.elapsed_ms) ? stats.elapsed_ms : undefined;
  const counts = modelMetrics(stats);
  const time = total === undefined ? t("未知") : duration(total);
  const allCalls = graph.runs.every(r => !r.usage_calls_cropped && r.usage_calls)
    ? graph.runs.flatMap(r => r.usage_calls ?? [])
    : undefined;
  const replaySource = statsReplaySource(stats, allCalls, graph.runs.some(r => r.usage_calls_cropped));
  const partial = graph.partial || stats.incomplete_usage_runs > 0 || stats.incomplete_tool_runs > 0;
  return { ...trace, time, counts, replaySource, choices, members: members.size, relationsIncomplete: !!graph.partial, partial, clock: total ?? trace.span,
    observed: total === undefined && trace.span > 0 };
}
