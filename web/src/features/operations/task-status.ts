import type { TaskStatus } from "../../api/types";

export const taskStates: Record<TaskStatus, string> = {
  open: "进行中", handover_pending: "待交接", completed: "已完成", cancelled: "已停止",
};
