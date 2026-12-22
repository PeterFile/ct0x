import type { ReactNode } from "react";
import type { AgentRun } from "../../api/types";
import { Avatar } from "../../Avatar";
import { connectionModelRef } from "../ConnectionModelSelect";
import { LogTime } from "./SessionLogs";
import { badgeTone } from "./shared";
import { runStates } from "./tasks";
import "./run-summary.css";

const trustLabels = { trusted_local: "受信本地执行", provider_sandbox: "Agent 沙箱", os_kernel_sandbox: "操作系统沙箱" };

function RunState({ state }: { state: AgentRun["state"] }) {
  return <dd className="run-state" data-state={state} data-tone={badgeTone(state)}>{runStates[state] || "状态未知"}</dd>;
}

function Moment({ label, at }: { label: string; at: string }) {
  return <div><dt>{label}</dt><dd><LogTime value={at} /></dd></div>;
}

export function RunSummary({ run, memberLabel, children, previous }: {
  run: AgentRun; memberLabel?: string; children?: ReactNode; previous?: boolean;
}) {
  const { receipt } = run;
  const different = receipt?.state && receipt.state !== run.state;
  const observation = receipt?.provider;
  const connection = observation?.connection;
  const reason = receipt?.reason?.trim() ? receipt.reason : run.reason;
  return <div className="run-summary">
    <div className="run-heading">
      <h3><Avatar id={run.member_id} size={24} /><span>{memberLabel || run.member_name || "成员不可见"}</span></h3>
      <dl>
        <div><dt>{previous ? "本轮状态（上次读取）" : "本轮状态"}</dt><RunState state={run.state} /></div>
        <Moment label="开始时间" at={run.created_at} />
        {run.cancel_requested_at && <Moment label="取消请求时间" at={run.cancel_requested_at} />}
      </dl>
      {children}
    </div>
    {receipt && (receipt.state || receipt.finished_at) && <dl data-different={!!different}>
      {receipt.state && <div><dt>回执状态</dt><RunState state={receipt.state} /></div>}
      {receipt.finished_at && <Moment label="终态回执时间" at={receipt.finished_at} />}
      {different && <div><dt className="sr-only">核对结果</dt><dd>与本轮状态不一致</dd></div>}
    </dl>}
    {reason && <dl className="run-reason"><div><dt>{receipt?.reason?.trim() ? "回执说明" : "运行说明"}</dt><dd>{reason}</dd></div></dl>}
    <dl>
      <div><dt>信任边界</dt><dd>{trustLabels[run.trust] || "未确认"}</dd></div>
      <div><dt>工作位置</dt><dd>{run.workspace_access?.trim() ? run.workspace_access : "未确认"}</dd></div>
    </dl>
    {connection && <dl>
      {connection.resolved_model && <div><dt>本轮模型</dt><dd>{connectionModelRef(connection.resolved_model)}</dd></div>}
      {connection.account_provider && <div><dt>本轮账户厂商</dt><dd>{connection.account_provider}</dd></div>}
      {connection.config_revision && <div><dt>本轮配置版本</dt><dd>{connection.config_revision}</dd></div>}
      {observation.observed_at && <Moment label="模型回执时间" at={observation.observed_at} />}
    </dl>}
  </div>;
}
