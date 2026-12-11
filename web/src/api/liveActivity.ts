import type { RunState } from "./types";

const phases = ["thinking", "responding", "working", "awaiting_receipt", "checking_receipt"] as const;
const toolKinds = ["read", "write", "edit", "command", "connector", "tool"] as const;
const toolStates = ["pending", "running", "succeeded", "failed"] as const;
const runStates: readonly RunState[] = [
  "starting", "running", "cancel_requested", "unknown", "not_started", "succeeded", "failed", "aborted", "truncated",
  "failed_reconciled", "aborted_after_crash",
];

type LiveTool = {
  index: number;
  kind: typeof toolKinds[number];
  state: typeof toolStates[number];
  name?: string;
  summary?: string;
};
type LivePhase = typeof phases[number];

export type LiveRunActivity = {
  turn_id: string;
  member_id: string;
  attempt_id?: string;
  steerable?: boolean;
  sequence: number;
  text: string;
  cropped: boolean;
  phase?: LivePhase;
  tools: LiveTool[];
  state?: RunState;
  reason?: string;
  closed: boolean;
};

type Frame = Pick<LiveRunActivity, "turn_id" | "sequence"> & Partial<Omit<LiveRunActivity, "turn_id" | "sequence">> & {
  project_id: string;
  channel_id: string;
  base_sequence?: number;
  replace?: boolean;
};

export function applyLiveActivity(runs: ReadonlyMap<string, LiveRunActivity>, data: string, project: string, channel: string) {
  if (!project || !channel || data.length > 4096) return runs;
  let frame: Frame;
  try {
    frame = JSON.parse(data);
  } catch {
    return runs;
  }
  if (!frame || frame.project_id !== project || frame.channel_id !== channel ||
      typeof frame.turn_id !== "string" || !frame.turn_id || !Number.isSafeInteger(frame.sequence) || frame.sequence <= 0 ||
      (frame.base_sequence !== undefined && !Number.isSafeInteger(frame.base_sequence)) ||
      (frame.attempt_id !== undefined && typeof frame.attempt_id !== "string") ||
      (frame.member_id !== undefined && typeof frame.member_id !== "string") ||
      (frame.steerable !== undefined && typeof frame.steerable !== "boolean") ||
      (frame.closed !== undefined && typeof frame.closed !== "boolean") ||
      (frame.replace !== undefined && typeof frame.replace !== "boolean") ||
      (frame.cropped !== undefined && typeof frame.cropped !== "boolean") ||
      (frame.text !== undefined && typeof frame.text !== "string") ||
      (frame.state !== undefined && !runStates.includes(frame.state)) ||
      (frame.reason !== undefined && typeof frame.reason !== "string") ||
      (frame.phase !== undefined && !phases.includes(frame.phase)) ||
      (frame.tools !== undefined && (!Array.isArray(frame.tools) || frame.tools.length > 32 ||
        frame.tools.some(tool => !tool || !Number.isSafeInteger(tool.index) || !toolKinds.includes(tool.kind) || !toolStates.includes(tool.state) ||
          (tool.name !== undefined && typeof tool.name !== "string") ||
          (tool.summary !== undefined && typeof tool.summary !== "string"))))) return runs;
  const previous = runs.get(frame.turn_id);
  if (previous && (frame.sequence <= previous.sequence || (previous.closed && !frame.closed))) return runs;
  if (!frame.closed && !frame.replace && frame.base_sequence !== (previous?.sequence ?? 0)) return runs;
  const text = (frame.replace ? "" : previous?.text ?? "") + (frame.text ?? "");
  const result = new Map(runs);
  if (frame.closed && previous && !previous.closed) result.delete(frame.turn_id);
  result.set(frame.turn_id, {
    turn_id: frame.turn_id,
    member_id: frame.member_id ?? previous?.member_id ?? "",
    attempt_id: frame.attempt_id ?? previous?.attempt_id,
    steerable: !frame.closed && (frame.steerable ?? previous?.steerable),
    sequence: frame.sequence,
    text: frame.closed ? "" : text.slice(-4096),
    cropped: !frame.closed && (frame.cropped ?? (!frame.replace && !!previous?.cropped || text.length > 4096)),
    phase: frame.phase ?? previous?.phase,
    tools: frame.closed ? [] : frame.tools ?? [],
    state: frame.closed ? frame.state : frame.state ?? previous?.state,
    reason: frame.closed ? frame.reason : undefined,
    closed: frame.closed === true,
  });
  if (result.size > 64) {
    const removable = [...result.values()].find(run => run.closed) ?? result.values().next().value;
    if (removable) result.delete(removable.turn_id);
  }
  return result;
}
