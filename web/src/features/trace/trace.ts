import { publicTool, type LiveTool } from "../../api/liveActivity";
import type { AgentRun, ExecutionReceipt } from "../../api/types";
import { toolAction } from "../toolAction";
import { runStates } from "../operations/tasks";
import { modelMetrics, type MeasuredRun, type RunTrace } from "./models";

const waitPhases = {
  awaiting_receipt: "等待回执",
  checking_receipt: "核对回执",
} as const;
const states = { pending: "等待执行", running: "进行中", succeeded: "操作成功", failed: "操作失败" };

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
  error?: string;
  start?: number;
  end?: number;
  failed?: boolean;
  point?: boolean;
};

const number = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });

function timestamp(value?: string) {
  const time = value ? Date.parse(value) : NaN;
  return Number.isFinite(time) && new Date(time).getUTCFullYear() > 1 ? time : undefined;
}

function elapsed(start?: number, end?: number) {
  if (start !== undefined && end !== undefined && end >= start) return end - start;
}

export function duration(ms: number) {
  if (ms > 0 && ms < 1000) return number.format(ms) + " 毫秒";
  return number.format(ms / 1000) + " 秒";
}

const prices = { provider_reported: "实报", cli_estimate: "估算", rate_estimate: "估算", subscription_equivalent: "订阅等价" };

function costLabel(cost: NonNullable<ExecutionReceipt["accounting"]>["cost"]) {
  if (!cost || !Object.hasOwn(prices, cost.basis) || !/^\d+(\.\d+)?$/.test(cost.amount) || !/^[A-Z]{3}$/.test(cost.currency)) return "未知";
  return prices[cost.basis] + " " + (cost.currency === "USD" ? "$" : cost.currency + " ") + cost.amount;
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
    return extra && extra !== action.name ? `${action.name} · ${extra}` : action.name;
  }
  if (tool.kind === "command") {
    if (tool.detail) return tool.detail;
    if (tool.summary && tool.summary !== action.name) return `${action.name} · ${tool.summary}`;
    return action.name;
  }
  if (tool.kind === "connector") {
    if (tool.detail) return tool.detail;
    if (tool.name || tool.summary) {
      const base = tool.name || "连接器";
      return tool.summary && tool.summary !== base ? `${base} · ${tool.summary}` : base;
    }
    return "调用连接器";
  }
  const extra = tool.detail || tool.summary;
  return extra && extra !== action.name ? `${action.name} · ${extra}` : action.name;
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
    const state = end === undefined ? "未见终点" : "已结束";
    if (phase.phase === "thinking") {
      steps.push({
        id: "phase-" + phase.sequence,
        kind: "model",
        icon: "thinking",
        name: cleanThinkingSummary(phase.summary) || "思考",
        state,
        start,
        end,
      });
    } else if (phase.phase === "responding") {
      steps.push({
        id: "phase-" + phase.sequence,
        kind: "model",
        icon: "text",
        name: "回答",
        state,
        start,
        end,
      });
    } else if (phase.phase === "awaiting_receipt" || phase.phase === "checking_receipt") {
      steps.push({
        id: "phase-" + phase.sequence,
        kind: "wait",
        icon: "wait",
        name: waitPhases[phase.phase],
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
    steps.push({
      id: "tool-" + tool.index,
      kind: tool.state === "pending" ? "wait" : "tool",
      icon: tool.kind,
      name: toolTitle(tool),
      state: raw.uncertain ? "结果待核对" : states[tool.state],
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
      name: "运行失败",
      state: "失败",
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
  const time = count(total) ? duration(total) : "未知";
  const separate = valid && count(write) && write <= usage.input_tokens - usage.cache_read_tokens;
  const executed = tools.filter(tool => tool.state !== "pending").length;
  const counts = measurement ? modelMetrics(measurement.stats) : {
    stats: undefined,
    total: valid ? number.format(tokens) : "未知",
    input: valid ? number.format(usage.input_tokens - usage.cache_read_tokens - (separate ? write : 0)) : "未知",
    output: valid ? number.format(usage.output_tokens) : "未知",
    read: valid ? number.format(usage.cache_read_tokens) : "未知",
    write: separate ? number.format(write) : "未知",
    calls: receipt?.first_call_usage ? "≥ 1" : "未知",
    tools: truncated ? executed ? "≥ " + number.format(executed) : "未知" : number.format(executed),
    costs: [costLabel(accounting?.cost)], notes: [],
  };
  const partial = truncated || receipt?.phases_cropped || run.active_phases_cropped || run.activity_next_cursor ||
    (measurement ? measurement.stats.incomplete_usage_runs > 0 || measurement.stats.incomplete_tool_runs > 0 : accounting?.complete === false);
  return { ...trace, time, counts, partial, measurement, clock: count(total) ? total : trace.span,
    observed: !count(total) && trace.span > 0 };
}

const links = {
  delegation: "委派", report: "交回", question: "等待回答", retry: "重试", discussion: "讨论接力", resume: "汇总续办",
};
const status = new Map(Object.entries({
  pending: "等待重试", claimed: "已认领", delivered: "已交回", active: "已委派", reported: "已汇报", suppressed: "已中止",
  open: "待回答", answered: "已回答", expired: "已过期", withdrawn: "已撤回",
}));

export function collaborationTrace(graph: RunTrace) {
  const choices = graph.runs.map((run, index) => {
    const ordinal = " · 第 " + (index + 1) + " 轮";
    return { id: run.id, label: (run.member_name || "成员不可见") + ordinal, ordinal };
  });
  const byID = new Map(choices.map(choice => [choice.id, choice]));
  const members = new Set(graph.runs.map(run => run.member_id));
  const steps: TraceStep[] = graph.runs.map((entry, index) => {
    const target = choices[index];
    const failed = entry.state === "failed" || entry.state === "failed_reconciled";
    const toolError = entry.stats.failed_tools > 0;
    const recordedMS = entry.state !== "unknown" && count(entry.stats?.elapsed_ms) ? entry.stats.elapsed_ms : undefined;
    return {
      id: "run-" + entry.id, kind: "run", icon: "run", memberID: entry.member_id, name: target.label, ordinal: target.ordinal, targets: [target],
      state: toolError && !failed ? runStates[entry.state] + " · 有工具失败" : runStates[entry.state],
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
    steps.push({
      id: link.kind + "-" + link.source_id, kind: waiting ? "wait" : "handoff", icon: waiting ? "wait" : "handoff",
      name: links[link.kind] + " · " + shown.label,
      ordinal: shown.ordinal,
      state: link.kind === "delegation" && !target && link.state === "active" ? "未见认领" : status.get(link.state) ?? "状态未知",
      targets: target ? [source, target] : [source],
      start: timestamp(link.created_at), end: timestamp(link.finished_at),
    });
  }
  const trace = timeline(steps);
  const stats = graph.stats;
  const total = !graph.partial && count(stats?.elapsed_ms) ? stats.elapsed_ms : undefined;
  const counts = modelMetrics(stats);
  const time = total === undefined ? "未知" : duration(total);
  const partial = graph.partial || stats.incomplete_usage_runs > 0 || stats.incomplete_tool_runs > 0;
  return { ...trace, time, counts, choices, members: members.size, relationsIncomplete: !!graph.partial, partial, clock: total ?? trace.span,
    observed: total === undefined && trace.span > 0 };
}
