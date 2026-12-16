import type { LiveRunActivity } from "../../api/liveActivity";

export const statuses = {
  starting: "正在准备",
  running: "执行中",
  cancel_requested: "等待停止回执",
  unknown: "运行结果待核对",
  not_started: "运行未能启动",
  succeeded: "",
  failed: "运行失败",
  aborted: "已停止",
  truncated: "回复未完成",
  failed_reconciled: "运行失败",
  aborted_after_crash: "已停止",
};

export const phases = {
  thinking: "正在思考",
  responding: "正在回复",
  working: "正在执行",
  awaiting_receipt: "执行中，等待提供方回执",
  checking_receipt: "正在核对执行回执",
};

export function liveStatusLabel(run: LiveRunActivity, fresh: boolean, waiting = false) {
  if (run.state === "cancel_requested" || (!run.closed && waiting)) return statuses.cancel_requested;
  if (!fresh && !run.closed) return "正在恢复运行进度";
  if (run.phase && (run.phase !== "thinking" || run.state !== "starting")) return phases[run.phase];
  return run.state ? statuses[run.state] : "正在同步进度";
}
