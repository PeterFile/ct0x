import type { RunState } from "./types";

const phases = ["thinking", "responding", "working", "awaiting_receipt", "checking_receipt"] as const;
const toolKinds = ["read", "write", "edit", "command", "connector", "tool"] as const;
const toolStates = ["pending", "running", "succeeded", "failed"] as const;
const activeStates: readonly RunState[] = ["starting", "running", "cancel_requested"];
const terminalStates: readonly RunState[] = [
  "unknown", "not_started", "succeeded", "failed", "aborted", "truncated", "failed_reconciled", "aborted_after_crash",
];
const maxParts = 64;
const maxText = 4096;
const encoder = new TextEncoder();

export type LiveTool = {
  index: number;
  kind: typeof toolKinds[number];
  state: typeof toolStates[number];
  name?: string;
  summary?: string;
};

type Frame = {
  project_id: string;
  channel_id: string;
  turn_id: string;
  member_id?: string;
  attempt_id?: string;
  steerable?: boolean;
  sequence: number;
  base_sequence?: number;
  replace?: boolean;
  text?: string;
  cropped?: boolean;
  phase?: typeof phases[number];
  tools?: LiveTool[];
  state?: RunState;
  reason?: string;
  closed?: boolean;
};

export type LivePart = { order: number; at: number } & (
  | { kind: "text"; value: string }
  | { kind: "tool"; tool: LiveTool }
  | { kind: "phase" }
  | { kind: "receipt"; reason?: string; discardedText: boolean }
);

export type LiveRunActivity = Pick<Frame, "turn_id" | "attempt_id" | "sequence" | "phase" | "state"> & {
  member_id: string;
  steerable: boolean;
  text: string;
  cropped: boolean;
  closed: boolean;
  parts: LivePart[];
};

function parseFrame(data: string, project: string, channel: string) {
  if (!project || !channel || data.length > 4096 || encoder.encode(data).length > 4096) return;
  let frame: Frame;
  try {
    frame = JSON.parse(data);
  } catch {
    return;
  }
  if (!frame || frame.project_id !== project || frame.channel_id !== channel ||
      typeof frame.turn_id !== "string" || !frame.turn_id || !Number.isSafeInteger(frame.sequence) || frame.sequence <= 0 ||
      (frame.base_sequence !== undefined && (!Number.isSafeInteger(frame.base_sequence) || frame.base_sequence < 0)) ||
      (frame.attempt_id !== undefined && typeof frame.attempt_id !== "string") ||
      (frame.member_id !== undefined && typeof frame.member_id !== "string") ||
      (frame.steerable !== undefined && typeof frame.steerable !== "boolean") ||
      (frame.closed !== undefined && typeof frame.closed !== "boolean") ||
      (frame.replace !== undefined && typeof frame.replace !== "boolean") ||
      (frame.cropped !== undefined && typeof frame.cropped !== "boolean") ||
      (frame.text !== undefined && typeof frame.text !== "string") ||
      (frame.state !== undefined && !(frame.closed ? terminalStates : activeStates).includes(frame.state)) ||
      (frame.reason !== undefined && typeof frame.reason !== "string") ||
      (frame.phase !== undefined && !phases.includes(frame.phase)) ||
      (frame.tools !== undefined && (!Array.isArray(frame.tools) || frame.tools.length > 12 ||
        frame.tools.some(tool => !tool || !Number.isSafeInteger(tool.index) || tool.index <= 0 ||
          !toolKinds.includes(tool.kind) || !toolStates.includes(tool.state) ||
          (tool.name !== undefined && typeof tool.name !== "string") ||
          (tool.summary !== undefined && typeof tool.summary !== "string")) ||
        new Set(frame.tools.map(tool => tool.index)).size !== frame.tools.length))) return;
  return frame;
}

function publicLabel(value: string | undefined, limit: number) {
  if (value && /^[\p{L}\p{N} ._()/-]+$/u.test(value) && encoder.encode(value).length <= limit) return value;
}

function textDelta(parts: LivePart[], previous: LiveRunActivity | undefined, frame: Frame) {
  const before = previous?.text ?? "";
  const next = frame.text ?? "";
  if (!frame.replace || !before) return next;
  if (next.startsWith(before)) return next.slice(before.length);

  let start = 0;
  let prefix = "";
  if (frame.cropped || previous?.cropped) {
    const expanded = next.indexOf(before);
    if (expanded >= 0) prefix = next.slice(0, expanded);
    else while (start < before.length && !next.startsWith(before.slice(start))) start++;
  } else if (next && parts.at(-1)?.kind !== "text") {
    return next;
  }

  let end = start;
  while (end < before.length && before[end] === next[prefix.length + end - start]) end++;
  let offset = before.length;
  for (let i = parts.length - 1; i >= 0 && offset > 0; i--) {
    const part = parts[i];
    if (part.kind !== "text") continue;
    offset -= part.value.length;
    const value = (offset <= 0 ? prefix : "") + part.value.slice(Math.max(0, start - offset), Math.max(0, end - offset));
    if (value) parts[i] = { ...part, value };
    else parts.splice(i, 1);
  }
  return next.slice(prefix.length + end - start);
}

function trimParts(parts: LivePart[]) {
  let cropped = false;
  while (parts.length > maxParts) {
    let first = parts.findIndex((part, i) => i < parts.length - 1 && (part.kind === "text" ||
      (part.kind === "tool" && part.tool.state === "succeeded")));
    if (first < 0) first = parts.findIndex(part => part.kind === "tool" && part.tool.state === "failed");
    parts.splice(Math.max(0, first), 1);
    cropped = true;
  }
  let remaining = maxText;
  for (let i = parts.length - 1; i >= 0; i--) {
    const part = parts[i];
    if (part.kind !== "text") continue;
    if (part.value.length > remaining) {
      if (remaining) parts[i] = { ...part, value: part.value.slice(-remaining).replace(/^[\uDC00-\uDFFF]/, "") };
      else parts.splice(i, 1);
      cropped = true;
    }
    remaining = Math.max(0, remaining - part.value.length);
  }
  return cropped;
}

type Runs = ReadonlyMap<string, LiveRunActivity>;

function latestOrder(runs?: Runs) {
  let order = 0;
  if (runs) for (const run of runs.values()) order = Math.max(order, run.parts.at(-1)?.order ?? 0);
  return order;
}

function nextParts(previous: LiveRunActivity | undefined, frame: Frame, order: number, at: number) {
  const position = () => ({ order: ++order, at });
  if (frame.closed) {
    if (!frame.state) return [];
    const parts = previous?.parts.filter(part => part.kind === "tool" && (part.tool.state === "failed" ||
      (frame.state !== "succeeded" && part.tool.state === "succeeded"))) ?? [];
    const reason = frame.reason && !/[\/\\\p{Cc}]/u.test(frame.reason) ? frame.reason : undefined;
    const discardedText = previous?.parts.some(part => part.kind === "text" || (part.kind === "receipt" && part.discardedText)) ?? false;
    parts.push({ ...position(), kind: "receipt", reason, discardedText });
    return parts;
  }

  const parts = previous?.parts.filter(part => part.kind !== "tool" || part.tool.state === "failed" ||
    part.tool.state === "succeeded" || (!frame.replace && !frame.tools) || frame.tools?.some(tool => tool.index === part.tool.index)) ?? [];
  const delta = textDelta(parts, previous, frame);
  const last = parts.at(-1);
  if (last?.kind === "phase") parts.pop();
  if (delta) {
    if (last?.kind === "text" && last.order === order) parts[parts.length - 1] = { ...last, value: last.value + delta };
    else parts.push({ ...position(), kind: "text", value: delta });
  }
  const beforeTools = parts.length;
  for (const { index, kind, state, name, summary } of frame.tools ?? []) {
    const tool = { index, kind, state, name: publicLabel(name, 40), summary: publicLabel(summary, 96) };
    const i = parts.findIndex(part => part.kind === "tool" && part.tool.index === index);
    const existing = parts[i];
    if (!existing) parts.push({ ...position(), kind: "tool", tool });
    else if (existing.kind === "tool" && existing.tool.state !== "failed" && existing.tool.state !== "succeeded") {
      parts[i] = { ...existing, tool };
    }
  }
  if (!parts.length || (!delta && beforeTools === parts.length && (last?.kind === "phase" ||
      (frame.phase && frame.phase !== previous?.phase && frame.phase !== "working")))) {
    parts.push(last?.kind === "phase" && last.order === order ? last : { ...position(), kind: "phase" });
  }
  return parts;
}

export function applyLiveActivity(runs: Runs, data: string, project: string, channel: string, prior?: Runs, at = Date.now()): Runs {
  const frame = parseFrame(data, project, channel);
  if (!frame) return runs;
  const current = runs.get(frame.turn_id);
  const previous = current ?? prior?.get(frame.turn_id);
  if (previous && ((previous.member_id && frame.member_id && frame.member_id !== previous.member_id) ||
      (previous.attempt_id && frame.attempt_id && frame.attempt_id !== previous.attempt_id))) return runs;
  if (!frame.closed && !frame.replace && frame.base_sequence !== (current?.sequence ?? 0)) return runs;
  const restarted = !current && !previous?.closed && frame.closed && frame.state === "unknown";
  if (!restarted && previous && frame.sequence <= previous.sequence) {
    if (!current && frame.sequence === previous.sequence && !!frame.closed === previous.closed) {
      return new Map(runs).set(frame.turn_id, previous);
    }
    return runs;
  }
  if (previous?.closed && frame.state && (previous.state !== "unknown" ||
      (frame.state !== "failed_reconciled" && frame.state !== "aborted_after_crash"))) return runs;
  if (previous?.closed && !frame.closed) return runs;

  const parts = nextParts(previous, frame, Math.max(latestOrder(runs), latestOrder(prior)), at);
  const trimmed = trimParts(parts);
  const text = (frame.replace ? "" : previous?.text ?? "") + (frame.text ?? "");
  const state = frame.closed ? frame.state : previous?.state === "cancel_requested" ? previous.state : frame.state ?? previous?.state;
  const result = new Map(runs);
  if (!previous || frame.state === "succeeded") {
    for (const [id, run] of runs) {
      if (run.state === "succeeded" && run.parts.length === 1) result.set(id, { ...run, parts: [] });
    }
  }
  if (frame.closed) result.delete(frame.turn_id);
  result.set(frame.turn_id, {
    turn_id: frame.turn_id,
    member_id: frame.member_id ?? previous?.member_id ?? "",
    attempt_id: frame.attempt_id ?? previous?.attempt_id,
    steerable: state === "running" && frame.steerable === true,
    sequence: frame.sequence,
    text: frame.closed ? "" : text.slice(-maxText),
    cropped: trimmed || (!frame.closed && (!!frame.cropped || (!frame.replace && !!previous?.cropped) || text.length > maxText)),
    phase: frame.closed ? undefined : frame.phase ?? previous?.phase,
    parts,
    state,
    closed: frame.closed === true,
  });
  if (result.size > 64) {
    const removable = [...result.values()].find(run => run.closed) ?? result.values().next().value;
    if (removable) result.delete(removable.turn_id);
  }
  return result;
}
