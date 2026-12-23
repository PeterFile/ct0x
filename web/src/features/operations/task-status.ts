import type { AvatarMood } from "../../Avatar";
import type { Task, TaskStatus } from "../../api/types";

export const taskStates: Record<TaskStatus, string> = {
  queued: "待开始", running: "进行中", waiting_answer: "等待你", blocked: "已受阻", partial: "部分完成", awaiting_review: "部分完成 · 待审阅",
  completed: "已完成", stopped: "已停止", failed: "执行失败",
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

const taskMoods: Record<ReturnType<typeof taskStatusState>, AvatarMood> = {
  queued: "waiting",
  running: "working",
  waiting_answer: "question",
  blocked: "blocked",
  partial: "waiting",
  awaiting_review: "waiting",
  completed: "completed",
  stopped: "unknown",
  failed: "blocked",
  paused: "unknown",
  pause_requested: "waiting",
};

export function taskStatusMood(task: Task): AvatarMood {
  return taskMoods[taskStatusState(task)];
}
