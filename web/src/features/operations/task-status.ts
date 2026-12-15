import type { TaskStatus } from "../../api/types";

export const taskStates: Record<TaskStatus, string> = {
  queued: "等待执行", running: "执行中", waiting_answer: "等待回答", blocked: "受阻",
  completed: "已完成", stopped: "已停止", failed: "失败",
};
