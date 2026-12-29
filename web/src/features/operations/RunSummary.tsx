import { t } from "../../i18n/ops";
import type { ReactNode } from "react";
import type { AgentRun } from "../../api/types";
import { Avatar } from "../../Avatar";
import { connectionModelRef } from "../ConnectionModelSelect";
import { Badge } from "../../ui/Badge";
import { statusTone } from "../../ui/format";
import { TimeHint } from "../../ui/RecordDisplay";
import { runStates } from "./tasks";
import "./run-summary.css";

const trustLabels = {
  get trusted_local() { return t("受信本地执行"); },
  get provider_sandbox() { return t("Agent 沙箱"); },
  get os_kernel_sandbox() { return t("操作系统沙箱"); },
};

function RunState({ state }: { state: AgentRun["state"] }) {
  return <dd className="run-state" data-state={state}>
    <Badge size="sm" data-tone={statusTone(state)}>{runStates[state] || t("状态未知")}</Badge>
  </dd>;
}

function Moment({ label, at }: { label: string; at: string }) {
  return <div><dt>{label}</dt><dd><TimeHint at={at} className="log-time" empty={t("未记录")} /></dd></div>;
}

const pendingReasons = new Map<string, Parameters<typeof t>[0]>([
  ["执行回执落盘失败，等待对账", "执行回执保存失败，结果待核对。"],
  ["进程回执与原执行不符，等待核对", "进程回执与原执行不符，等待核对。"],
  ["未核实本轮输入接收回执，等待对账", "未确认本轮输入已接收，等待对账。"],
  ["执行终态未确认，等待对账", "执行结果尚未确认，等待对账。"],
  ["普通会话未取得匹配的内核停止回执，需对账", "普通会话未取得匹配的内核停止回执，需对账。"],
  ["执行端未取得内核停止回执，保留写入锁等待对账", "原生执行端未取得内核停止回执，写入锁仍保留，等待对账。"],
  ["工作树卷写入能力或执行端终态未确认，保留写入锁等待对账", "工作树写入能力或执行端终态尚未确认，写入锁仍保留，等待对账。"],
  ["服务重启，等待执行对账", "服务重启，执行结果待核对。"],
  ["原执行方式已停用，无法确认进程退出", "原执行方式已停用，无法确认原进程已退出。"],
]);

function reasonText(run: AgentRun, reason: string) {
  if (reason === "执行未完成，查看运行状态或对账") return t("执行未完成，请查看运行状态或对账。");
  if (run.state === "unknown") {
    const message = pendingReasons.get(reason);
    return message ? t(message) : reason;
  }
  if (run.state === "aborted_after_crash" && !run.reconciliation && reason === "已取消，提供方未启动") {
    return t("提供方未启动，已取消。");
  }
  return reason;
}

function RunReasons({ run }: { run: AgentRun }) {
  const receipt = run.receipt?.reason?.trim() ? run.receipt.reason : undefined;
  const reason = run.reason?.trim() && (!receipt || (run.state !== "succeeded" && receipt !== run.reason)) ? run.reason : undefined;
  if (!reason && !receipt) return null;
  return <dl className="run-reason">
    {reason && <div><dt>{t("运行说明")}</dt><dd>{reasonText(run, reason)}</dd></div>}
    {receipt && <div><dt>{t("回执说明")}</dt><dd>{reason ? receipt : reasonText(run, receipt)}</dd></div>}
  </dl>;
}

export function RunSummary({ run, memberLabel, children, previous }: {
  run: AgentRun; memberLabel?: string; children?: ReactNode; previous?: boolean;
}) {
  const { receipt } = run;
  const different = receipt?.state && receipt.state !== run.state;
  const observation = receipt?.provider;
  const connection = observation?.connection;
  return <div className="run-summary">
    <div className="run-heading">
      <h3><Avatar id={run.member_id} size={24} /><span>{memberLabel || run.member_name || t("成员不可见")}</span></h3>
      <dl>
        <div><dt>{previous ? t("本轮状态（上次读取）") : t("本轮状态")}</dt><RunState state={run.state} /></div>
        <Moment label={t("开始时间")} at={run.created_at} />
        {run.cancel_requested_at && <Moment label={t("取消请求时间")} at={run.cancel_requested_at} />}
      </dl>
      {children}
    </div>
    {receipt && (receipt.state || receipt.finished_at) && <dl data-different={!!different}>
      {receipt.state && <div><dt>{t("回执状态")}</dt><RunState state={receipt.state} /></div>}
      {receipt.finished_at && <Moment label={t("终态回执时间")} at={receipt.finished_at} />}
      {different && <div><dt className="sr-only">{t("核对结果")}</dt><dd>{t("与本轮状态不一致")}</dd></div>}
    </dl>}
    <RunReasons run={run} />
    <dl>
      <div><dt>{t("信任边界")}</dt><dd>{trustLabels[run.trust] || t("未确认")}</dd></div>
      <div><dt>{t("工作位置")}</dt><dd>{run.workspace_access?.trim() ? run.workspace_access : t("未确认")}</dd></div>
    </dl>
    {connection && <dl>
      {connection.resolved_model && <div><dt>{t("本轮模型")}</dt><dd>{connectionModelRef(connection.resolved_model)}</dd></div>}
      {connection.account_provider && <div><dt>{t("本轮账户厂商")}</dt><dd>{connection.account_provider}</dd></div>}
      {connection.config_revision && <div><dt>{t("本轮配置版本")}</dt><dd>{connection.config_revision}</dd></div>}
      {observation.observed_at && <Moment label={t("模型回执时间")} at={observation.observed_at} />}
    </dl>}
  </div>;
}
