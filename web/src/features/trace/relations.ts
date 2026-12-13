import type { AgentRun, RunState, Scope } from "../../api/types";

export type TraceStats = {
  elapsed_ms?: number;
  failed_runs: number;
};

export type TraceRun = {
  id: string;
  task_id?: string;
  member_id: string;
  member_name: string;
  state: RunState;
  created_at: string;
  accepted_at?: string;
  finished_at?: string;
  stats: TraceStats;
};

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
  return graph.project_id === run.project_id && graph.channel_id === run.channel_id &&
    entry.id === run.id && entry.member_id === run.member_id && entry.task_id === run.task_id;
}

export function relatedTrace(run: AgentRun, graph?: RunTrace) {
  if (!graph || graph.run_id !== run.id || graph.task_id !== run.task_id || !Array.isArray(graph.runs) || !Array.isArray(graph.links)) return;
  const anchor = graph.runs.find(entry => entry.id === run.id);
  if (anchor && matchesRun(graph, anchor, run) && (graph.runs.length > 1 || graph.links.length)) return graph;
}
