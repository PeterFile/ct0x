import type { Scope } from "../api/types";
import type { RunTrace, TraceRun, TraceStats } from "../features/trace/models";

export function traceResponse({ project_id, channel_id, task_id, id, member_id, state, created_at }:
  Scope & Pick<TraceRun, "id" | "task_id" | "member_id" | "state" | "created_at">, member_name: string, toolCalls = 1) {
  const stats: TraceStats = {
    usage: { input: 0, output: 0, cache_read: 0, cache_write: 0, calls: 0, aggregates: 0,
      actual_costs: 0, estimated_costs: 0, subscription_costs: 0, unknown_costs: 0,
      actual_usd: 0, estimated_usd: 0, subscription_usd: 0, unknown_cache_writes: 0 },
    incomplete_usage_runs: 1, tool_calls: toolCalls, failed_tools: 0, failed_runs: 0, incomplete_tool_runs: state === "running" ? 1 : 0,
  };
  const trace: RunTrace = {
    project_id, channel_id, task_id, run_id: id, links: [], stats,
    runs: [{ id, member_id, member_name, task_id, created_at, state, stats }],
  };
  return Response.json(trace);
}
