import { t } from "../../i18n/ops";
import { useSyncExternalStore } from "react";
import { pendingWrites, subscribeJournal } from "../../api/client";
import type { AgentRun, Attempt, RunState } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { Form, Submit } from "../../ui/FormControls";
import { id, projectPath, type Write } from "./shared";
import "./run-cancel.css";

function active(state: RunState) {
  return state === "running" || state === "starting";
}

export function matchesExecution(run: AgentRun) {
  const attempt = run.attempt;
  if (!attempt) return true;
  return !!attempt.id && attempt.project_id === run.project_id && attempt.channel_id === run.channel_id &&
    !!attempt.task_id && attempt.task_id === run.task_id && attempt.turn_id === run.id &&
    (attempt.actor_id === run.member_id || attempt.actor_id === "user") &&
    (!active(run.state) || active(attempt.state));
}

export function CancelReceipt({ receipt }: { receipt: Attempt }) {
  return <p role="status" className="run-cancel-receipt">
    <span className="muted">{t("取消回执")}</span>
    <span>{receipt.state === "aborted" ? t("本轮执行已终止。") : t("取消请求已发出，等待执行终态回执。")}</span>
  </p>;
}

export function RunCancel({ run, memberLabel, write, receipt, onCancel }: {
  run: AgentRun; memberLabel?: string; write: Write;
  receipt?: Attempt; onCancel: (result: Attempt) => void;
}) {
  const execution = run.attempt ?? run;
  const endpoint = projectPath(run) + "/attempts/" + id(execution.id) + "/cancel";
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().some(item =>
    item.method === "POST" && item.path === endpoint));
  const member = memberLabel || run.member_name || t("成员不可见");
  const scope = run.attempt ? t("任务执行") : t("运行");
  const here = write.path === endpoint;
  const requested = run.cancel_requested_at || run.attempt?.cancel_requested_at;
  const allowed = active(run.state) && !receipt && !requested;

  async function submit() {
    if (!allowed || write.busy || pending) return;
    const result = await write.send<Attempt>(endpoint, "POST", null, {
      target: `${member} ${scope}`, action: t("请求取消"), receipt: "",
    });
    if (result) onCancel(result);
  }

  return <>
    {allowed && <Disclosure variant="plain" className="run-cancel" summaryProps={{ className: "danger" }} label={t("取消运行")}>
      <Form onSubmit={submit}>
        <p>{member} {scope}</p>
        <p>{t("仅请求停止本轮执行，实际结果以终态回执为准。")}</p>
        <Submit label={t("确认请求取消")} busy={write.busy || pending} tone="danger-solid" />
      </Form>
    </Disclosure>}
    {pending && !(here && (write.busy || write.feedback)) &&
      <p role="status">{t("本轮取消请求待确认，请在收件箱查看结果。")}</p>}
    {!pending && (active(run.state) || run.state === "cancel_requested") &&
      (receipt ? <CancelReceipt receipt={receipt} /> :
        requested && <p role="status">{t("取消请求已发出，等待执行终态回执。")}</p>)}
  </>;
}
