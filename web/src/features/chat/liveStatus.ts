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

const endings = {
  not_started: ["未能启动", "提供方未能启动，请查看运行日志。"],
  failed: ["执行失败", "提供方报告执行失败，请查看运行日志。"],
  truncated: ["回复中断", "提供方未完成本轮回复，请查看运行日志。"],
} as const;

export function liveReceipt(run: LiveRunActivity, reason?: string) {
  const state = run.state;
  if (state === "unknown" && reason === "请核对原运行。在确认前，执行锁会保留。") {
    return { label: "结果未知，核实前保留执行锁。", reason: undefined };
  }
  if (state === "not_started" || state === "failed" || state === "truncated") {
    const [label, fallback] = endings[state];
    return { label, reason: !reason?.trim() || reason === fallback || reason === label ? "请查看运行日志" : reason };
  }
  return { label: liveStatusLabel(run, true), reason };
}
