import { t } from "../../i18n/chat";
import { errorMessage } from "../../i18n/remote";
import type { LiveRunActivity } from "../../api/liveActivity";

export const statuses = {
  get starting() { return t("正在准备"); },
  get running() { return t("执行中"); },
  get cancel_requested() { return t("等待停止回执"); },
  get unknown() { return t("运行结果待核对"); },
  get not_started() { return t("运行未能启动"); },
  succeeded: "",
  get failed() { return t("运行失败"); },
  get aborted() { return t("已停止"); },
  get truncated() { return t("回复未完成"); },
  get failed_reconciled() { return t("运行失败"); },
  get aborted_after_crash() { return t("已停止"); },
};

export const phases = {
  get thinking() { return t("正在思考"); },
  get responding() { return t("正在回复"); },
  get working() { return t("正在执行"); },
  get awaiting_receipt() { return t("执行中，等待提供方回执"); },
  get checking_receipt() { return t("正在核对执行回执"); },
};

export function liveStatusLabel(run: LiveRunActivity, fresh: boolean, waiting = false) {
  if (run.state === "cancel_requested" || (!run.closed && waiting)) return statuses.cancel_requested;
  if (!fresh && !run.closed) return t("正在恢复运行进度");
  if (run.phase && (run.phase !== "thinking" || run.state !== "starting")) return phases[run.phase];
  return run.state ? statuses[run.state] : t("正在同步进度");
}

export function directRosterNotice(reason: string) {
  if (reason === "私聊未启动，Bot 的公开资料已变化") return t(reason);
}

const endings = {
  not_started: ["未能启动", "提供方未能启动，请查看运行日志。"],
  failed: ["执行失败", "提供方报告执行失败，请查看运行日志。"],
  truncated: ["回复中断", "提供方未完成本轮回复，请查看运行日志。"],
} as const;

export function liveReceipt(run: LiveRunActivity, reason?: string) {
  const state = run.state;
  if (state === "unknown" && reason) {
    const detail = reason.replace(/(?:请核对原运行。在确认前，执行锁会保留。|暂时无法确认是否完成，不会自动重做。(?:请先核对原消息或任务中的结果。)?)$/u, "");
    if (detail !== reason) return {
      label: t("暂时无法确认是否完成，不会自动重做。请先核对原消息或任务中的结果。"),
      reason: detail === "已请求停止。" || detail === "已请求停止，执行结果未确认。" ? t("已请求停止本轮。") : detail || undefined,
    };
  }
  if (state === "not_started" && reason === "Bot 的公开资料已变化，本轮未启动") {
    return { label: t("未能启动"), reason: t("Bot 的公开资料已变化") };
  }
  if (state === "not_started" || state === "failed" || state === "truncated") {
    const [label, fallback] = endings[state];
    const generic = !reason || !reason.trim() || reason === fallback || reason === label || reason === "请先检查已有结果和文件，再决定是否重试。";
    return { label: t(label), reason: generic ? t("请先检查已有结果和文件，再决定是否重试。") : errorMessage(reason) };
  }
  return { label: liveStatusLabel(run, true), reason };
}
