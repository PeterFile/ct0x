import type { Task } from "../../api/types";
import { taskStatusState } from "./task-status";
import "./status-mark.css";

const marks = {
  waiting_dependencies: "M8 4.5V8l2.5 1.5", dependency_failed: "M8 4.5v4M8 11.5v.1",
  queued: "", running: "", waiting_answer: "M8 4.5v4M8 11.5v.1", awaiting_review: "M5 8l2 2 4-4",
  blocked: "M5 8h6", partial: "M8 4a4 4 0 0 1 0 8Z", completed: "M5 8l2 2 4-4",
  failed: "M5.5 5.5l5 5m0-5-5 5", stopped: "M4 12l8-8", paused: "M6.5 5.5v5m3-5v5",
  pause_requested: "M6.5 5.5v5m3-5v5", transferred: "M4 8h8m-3-3 3 3-3 3",
};

export type MarkState = keyof typeof marks;

export function StatusMark({ state }: { state: MarkState }) {
  const dashed = state === "queued" || state === "pause_requested" || state === "dependency_failed";
  return <svg aria-hidden="true" className="status-mark" data-state={state} viewBox="0 0 16 16" width="14" height="14"
    fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
    <circle cx="8" cy="8" r="6.5" strokeDasharray={dashed ? "2 3.1" : state === "running" ? "30 12" : undefined} />
    {marks[state] && <path d={marks[state]} />}
  </svg>;
}

export function TaskMark({ task }: { task: Task }) {
  return <StatusMark state={taskStatusState(task)} />;
}
