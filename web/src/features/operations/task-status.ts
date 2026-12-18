import type { Task, TaskStatus } from "../../api/types";

export const taskStates: Record<TaskStatus, string> = {
  queued: "等待执行", running: "执行中", waiting_answer: "等待回答", blocked: "受阻", partial: "部分完成", awaiting_review: "待验收",
  completed: "已完成", stopped: "已停止", failed: "失败",
};

export function taskStatusState(task: Task) {
  if (task.pause_state === "requested") return "pause_requested";
  if (task.pause_state === "paused") return "paused";
  return task.status;
}

export function taskStatusLabel(task: Task) {
  if (task.pause_state === "requested") return "已请求暂停";
  if (task.pause_state === "paused") return "已暂停";
  return taskStates[task.status];
}
