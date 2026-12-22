import { useSyncExternalStore } from "react";
import { pendingWrites, subscribeJournal } from "../../api/client";
import type { AgentRun, Attempt, RunState } from "../../api/types";
import { Form, id, projectPath, Submit, type PanelContext, type Write } from "./shared";
import "./run-cancel.css";

function active(state: RunState) {
  return state === "running" || state === "starting";
}

export function matchesExecution(run: AgentRun) {
  const attempt = run.attempt;
  return !attempt || (!!attempt.id && attempt.project_id === run.project_id &&
    (!attempt.channel_id || attempt.channel_id === run.channel_id) && (!attempt.turn_id || attempt.turn_id === run.id) &&
    (!attempt.actor_id || attempt.actor_id === run.member_id) && (!attempt.task_id || attempt.task_id === run.task_id) &&
    (!active(run.state) || active(attempt.state)));
}

export function CancelReceipt({ receipt, identify }: { receipt: Attempt; identify?: boolean }) {
  return <p role="status">
    {identify && <span className="ops-write-target">{receipt.task_id ? "任务执行" : "运行"} {receipt.id}</span>}
    {receipt.state === "aborted" ? "本轮执行已终止。" : "取消请求已提交，等待执行终态回执。"}
  </p>;
}

export function RunCancel({ run, memberLabel, write, feedbackSlot, receipt, onCancel }: {
  run: AgentRun; memberLabel?: string; write: Write; feedbackSlot?: PanelContext["feedbackSlot"];
  receipt?: Attempt; onCancel: (result: Attempt) => void;
}) {
  const execution = run.attempt ?? run;
  const endpoint = projectPath(run) + "/attempts/" + id(execution.id) + "/cancel";
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().some(item =>
    item.method === "POST" && item.path === endpoint));
  const accepted = receipt?.id === execution.id && receipt.project_id === run.project_id ? receipt : undefined;
  const member = memberLabel || run.member_name || "成员不可见";
  const scope = run.attempt ? "任务执行" : "运行";
  const here = write.path === endpoint;
  const requested = accepted?.state === "cancel_requested" || run.cancel_requested_at || run.attempt?.cancel_requested_at;
  const allowed = active(run.state) && !accepted && !requested;

  async function submit() {
    if (!allowed || write.busy || pending) return;
    const result = await write.send<Attempt>(endpoint, "POST", null, {
      target: `${member} · ${scope} ${execution.id}`, action: "请求取消", receipt: "",
    });
    if (result) onCancel(result);
  }

  return <>
    {allowed && <details className="run-cancel"><summary className="danger">取消运行</summary>
      <Form onSubmit={submit}>
        <p>{member} · {scope} <code>{execution.id}</code></p>
        <p>仅请求停止本轮执行，实际结果以终态回执为准。</p>
        <Submit label="确认请求取消" busy={write.busy || pending} tone="danger-solid" />
      </Form>
    </details>}
    {here && write.feedback && <div className="run-cancel-feedback" ref={feedbackSlot} />}
    {pending && !(here && write.feedback) &&
      <p role="status">本轮取消请求待确认，请在「写入待确认」核对原请求。</p>}
    {!pending && (active(run.state) || run.state === "cancel_requested") &&
      (accepted ? <CancelReceipt receipt={accepted} /> :
        requested && <p role="status">取消请求已提交，等待执行终态回执。</p>)}
  </>;
}
