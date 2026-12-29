import { t } from "../../i18n/tasks";
import type { AvatarMood } from "../../Avatar";
import type { Task, TaskStatus } from "../../api/types";

export const taskStates: Record<TaskStatus, string> = {
  get waiting_dependencies() { return t("等待前置"); },
  get dependency_failed() { return t("前置失败"); },
  get queued() { return t("待开始"); },
  get running() { return t("进行中"); },
  get waiting_answer() { return t("等待你"); },
  get blocked() { return t("已受阻"); },
  get partial() { return t("部分完成"); },
  get awaiting_review() { return t("部分完成 待审阅"); },
  get completed() { return t("已完成"); },
  get stopped() { return t("已停止"); },
  get failed() { return t("执行失败"); },
};

export function taskStatusState(task: Pick<Task, "pause_state" | "status">) {
  if (task.pause_state === "requested") return "pause_requested";
  if (task.pause_state === "paused") return "paused";
  return task.status;
}

export function taskStatusLabel(task: Pick<Task, "pause_state" | "status">) {
  if (task.pause_state === "requested") return t("已请求暂停");
  if (task.pause_state === "paused") return t("已暂停");
  return taskStates[task.status];
}

const taskMoods: Record<ReturnType<typeof taskStatusState>, AvatarMood> = {
  queued: "waiting",
  running: "working",
  waiting_answer: "question",
  waiting_dependencies: "waiting",
  dependency_failed: "blocked",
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
