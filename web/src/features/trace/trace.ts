import type { UsageCall } from "../../api/usage";
import { publicTool, type LiveTool } from "../../api/liveActivity";
import type { AgentRun, ExecutionReceipt } from "../../api/types";
import { toolAction } from "../toolAction";
import { runStates } from "../operations/tasks";
import { modelMetrics, publicModel, type MeasuredRun, type RunTrace } from "./models";

const phases = {
  thinking: "模型思考", responding: "组织回复", working: "执行工作",
  awaiting_receipt: "等待回执", checking_receipt: "核对回执",
};
const states = { pending: "等待执行", running: "进行中", succeeded: "操作成功", failed: "操作失败" };

export type TraceStep = {
  id: string;
  kind: "phase" | "wait" | "tool" | "result" | "run" | "handoff" | "model";
  call?: UsageCall;
  memberID?: string;
  ordinal?: string;
  recordedMS?: number;
  targets?: { id: string; label: string; ordinal: string }[];
  name: string;
  toolKind?: LiveTool["kind"];
  queued?: boolean;
  group?: string;
  auxiliary?: boolean;
  state: string;
  detail?: string;
  source: string;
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

function describeWork(rows: TraceStep[]) {
  let work: TraceStep | undefined;
  for (const row of rows) {
    if (row.kind === "phase") {
      work = row.name === phases.working && row.start !== undefined ? row : undefined;
      continue;
    }
    const at = row.start ?? row.end;
    if (!work || !row.toolKind || at === undefined || (work.end !== undefined && at > work.end)) continue;
    work.auxiliary = true;
    if (work.end === undefined || row.kind !== "tool" || row.start === undefined || row.start >= work.end) continue;
    const detail = "含" + row.name;
    if (row.end === undefined || row.end < row.start || row.end > work.end || (work.detail && work.detail !== detail)) {
      work.detail = undefined;
      work = undefined;
    } else work.detail = detail;
  }
}

export function runTrace(run: AgentRun, measurement?: MeasuredRun) {
  const receipt = run.receipt;
  const tools = receipt?.tools ?? run.active_tools ?? [];
  const steps: TraceStep[] = [];
  for (const [index, call] of (measurement?.usage_calls ?? []).entries()) {
    const end = timestamp(call.time);
    steps.push({
      id: "model-" + index, kind: "model", name: "模型调用 " + (index + 1), detail: publicModel(call.model),
      source: "模型用量回执", state: "已记录", end, point: true, call, group: end === undefined ? undefined : "model",
    });
  }
  for (const phase of receipt?.phases ?? run.active_phases ?? []) {
    const end = timestamp(phase.finished_at);
    const wait = phase.phase === "awaiting_receipt" || phase.phase === "checking_receipt";
    steps.push({
      id: "phase-" + phase.sequence, kind: wait ? "wait" : "phase", name: phases[phase.phase],
      state: end === undefined ? "未见终点" : "已结束", source: "公开运行阶段",
      start: timestamp(phase.started_at), end,
    });
  }
  for (const raw of tools) {
    const tool = publicTool(raw);
    const { name, detail: summary } = toolAction(tool);
    const detail = summary === name ? undefined : summary;
    const start = timestamp(raw.started_at);
    const pending = timestamp(raw.pending_at);
    const source = tool.source === "platform" ? "平台工具" : tool.source === "native" ? "原生工具" : "工具回执";
    if (pending !== undefined && raw.state !== "pending") {
      steps.push({ id: "pending-" + tool.index, kind: "wait", name: "等待执行 · " + name, source: source + " · 第 " + tool.index + " 次", detail,
        queued: true, auxiliary: elapsed(pending, start) !== undefined,
        state: start === undefined ? "未见开始" : "已开始执行", start: pending, end: start });
    }
    const end = timestamp(raw.finished_at);
    const identified = tool.name || tool.kind === "read" || tool.kind === "write" || tool.kind === "edit" ||
      (tool.kind === "command" && detail);
    const hiddenCommand = tool.kind === "command" && raw.summary && !tool.summary;
    const group = tool.state === "succeeded" && !raw.uncertain && !hiddenCommand && elapsed(start, end) !== undefined && identified
      ? [tool.source, tool.kind, tool.name, name, tool.kind === "command" ? detail : ""].join(":") : undefined;
    steps.push({
      id: "tool-" + tool.index, kind: tool.state === "pending" ? "wait" : "tool", name,
      toolKind: tool.kind, queued: tool.state === "pending", group, detail,
      source: [source, tool.name !== name && tool.name, "第 " + tool.index + " 次"].filter(Boolean).join(" · "),
      state: raw.uncertain ? "结果待核对" : states[tool.state],
      start: tool.state === "pending" ? pending : start, end, failed: tool.state === "failed",
    });
  }
  if (steps.length && (run.state === "failed" || run.state === "failed_reconciled") && !steps.some(s => s.failed)) {
    steps.push({ id: "failure", kind: "result", name: "运行失败", source: "执行回执", state: "失败",
      end: timestamp(receipt?.finished_at), point: true, failed: true });
  }
  const created = timestamp(run.created_at);
  const finished = receipt?.state === "unknown" ? undefined : timestamp(receipt?.finished_at);
  const total = measurement ? measurement.stats.elapsed_ms : elapsed(created, finished);
  const trace = timeline(steps, created, finished);
  describeWork(trace.rows);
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
  const first = trace.rows[0]?.at;
  const accepted = timestamp(run.accepted_at ?? receipt?.accepted_at);
  const leadIn = created !== undefined && created === trace.from && first !== undefined && first > created &&
    (finished === undefined || first <= finished) ? {
      elapsed: first - created,
      preparation: accepted !== undefined && accepted >= created && accepted <= first ? accepted - created : undefined,
    } : undefined;
  return { ...trace, time, counts, partial, measurement, leadIn, clock: count(total) ? total : trace.span,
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
      id: "run-" + entry.id, kind: "run", memberID: entry.member_id, name: target.label, ordinal: target.ordinal, targets: [target],
      source: "运行认领记录", state: toolError && !failed ? runStates[entry.state] + " · 有工具失败" : runStates[entry.state],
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
      id: link.kind + "-" + link.source_id, kind: waiting ? "wait" : "handoff", name: links[link.kind],
      detail: shown.label, ordinal: shown.ordinal,
      source: target ? source.label + " → " + target.label : source.label,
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
