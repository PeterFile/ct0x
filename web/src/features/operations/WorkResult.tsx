import { useState } from "react";
import { request } from "../../api/client";
import type { AgentRun, Attempt, ReconcileResult } from "../../api/types";
import { t } from "../../i18n/execution";
import { AlertBanner } from "../../ui/Alert";
import { Dialog } from "../../ui/Dialog";
import { timestamp } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { ArtifactLink } from "../artifacts/ArtifactNavigation";
import { RunFiles, useRunFiles } from "../changes/RunFiles";
import { duration } from "../trace/trace";
import { ExecutionRecovery, readFailure, resultText } from "./ExecutionRecovery";
import { CancelReceipt, matchesExecution, RunCancel } from "./RunCancel";
import { RunMessageLinks } from "./RunMessageLinks";
import { id, useRead, useWrite, type ApiRequest, type PanelContext } from "./shared";
import { runStates } from "./tasks";

type Target = NonNullable<PanelContext["focusedRun"]> & {
  project_id?: string;
  channel_id?: string;
  task_id?: string;
  readOnly?: boolean;
};

type Props = Pick<PanelContext, "onMessageJump" | "revision"> & {
  target: Target;
  onClose: () => void;
  load?: ApiRequest;
};

function matchesTarget(run: AgentRun, target: Target) {
  return !!target.id && run.id === target.id && !!target.member && run.member_id === target.member &&
    !!run.project_id && !!run.channel_id && (!target.project_id || run.project_id === target.project_id) &&
    (!target.channel_id || run.channel_id === target.channel_id) && (!target.task_id || run.task_id === target.task_id) &&
    matchesExecution(run) && (!run.attempt || (run.state !== "unknown" && run.state !== "cancel_requested") || run.state === run.attempt.state);
}

function reason(run: AgentRun) {
  if (run.state !== "failed" && run.state !== "truncated" && run.state !== "not_started") return;
  const outcome = run.receipt?.provider?.outcome;
  if (outcome === "model_network_failure") return t("服务暂时无法连接，请检查网络后重试。");
  if (outcome === "model_quota_exhausted" || outcome === "model_credits_exhausted") return t("额度不足，请到模型与账号查看可用额度。");
  if (outcome?.endsWith("_spend_limited")) return t("本次费用已达上限，请查看用量分析。");
  return t("工作未完成。请检查已有回复和文件后再决定是否重试。");
}

export function WorkResult({ target, revision, onClose, onMessageJump, load = request }: Props) {
  const [retry, setRetry] = useState(0);
  const [cancelled, setCancelled] = useState<Attempt>();
  const [settled, setSettled] = useState<ReconcileResult>();
  const refresh = () => setRetry(value => value + 1);
  const context: PanelContext = {
    request: load, revision: revision + retry, members: [],
    onMessageJump: onMessageJump && (origin => { onClose(); onMessageJump(origin); }),
  };
  const detail = useRead<AgentRun>(context, target.id ? "/api/v1/me/agent-runs/" + id(target.id) : undefined, true);
  const run = detail.data && matchesTarget(detail.data, target) ? detail.data : undefined;
  const files = useRunFiles(context, run);
  const write = useWrite(load, refresh);
  const execution = run?.attempt ?? run;
  const active = run && ["running", "starting", "unknown", "cancel_requested"].includes(run.state);
  const stopped = cancelled && (!execution || cancelled.id === execution.id && cancelled.project_id === execution.project_id) ? cancelled : undefined;
  const reply = run?.reply;
  const sent = run && reply && reply.id === run.reply_message_id && reply.project_id === run.project_id &&
    reply.channel_id === run.channel_id && reply.sender_id === run.member_id && reply.source_kind === "member";
  const error = detail.error ? readFailure(detail.status) : !target.id || detail.data && !run ? t("这次工作和原来的记录不符，无法操作。") : undefined;
  return <Dialog open onDismiss={onClose} title={t("工作结果")} bodyClassName="ws-stack" busy={write.busy}>
    {settled && <p role="status">{resultText(settled)}</p>}
    {!settled && !run && stopped && <CancelReceipt receipt={stopped} />}
    <Data {...detail} data={run} error={error} label={t("工作结果")} retry={target.id ? detail.retry : undefined}>
      {run && execution && <>
        <h3>{run.member_name || target.name || t("成员")}</h3>
        {!settled && <p>{stopped && active && stopped.state !== run.state && t("上次读取的状态") + " "}{runStates[run.state]}</p>}
        <div>{t("开始时间")} {timestamp(run.created_at)} {run.elapsed_ms !== undefined && run.elapsed_ms >= 0 && t("耗时 {0}", duration(run.elapsed_ms))}</div>
        {run.cancel_requested_at && <div>{t("取消请求时间")} {timestamp(run.cancel_requested_at)}</div>}
        {reason(run) && <p>{reason(run)}</p>}
        {sent && <div><h4>{t("已发送答复")}</h4><p className="ops-prose">{reply.content}</p></div>}
        <RunMessageLinks key={context.revision} run={run} context={context} />
        <ArtifactLink target={{ project_id: run.project_id, channel_id: run.channel_id, run_id: run.id }} onLeave={onClose}>
          {t("查看交付文件")}
        </ArtifactLink>
        {files.error ? <AlertBanner size="sm" variant="danger" title={t("无法核实文件差异，请在原工作目录中检查当前文件。")}
          action={{ label: t("重新检查"), onClick: refresh }} /> : <RunFiles run={run} files={files} />}
        {active && !settled && !target.readOnly && <>
          <RunCancel run={run} memberLabel={run.member_name || target.name} write={write} receipt={stopped} onCancel={setCancelled} />
          <ExecutionRecovery attempt={{ ...execution, process: run.process, turn_id: run.id, actor_id: run.member_id }}
            open={target.target === "reconcile"} load={load} onSettled={result => { setSettled(result); refresh(); }} />
        </>}
      </>}
    </Data>
    {write.feedback}
  </Dialog>;
}
