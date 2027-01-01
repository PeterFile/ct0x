import { useEffect, useState, useSyncExternalStore } from "react";
import { checkReconcileReceipt, readJournal, ReconcileMismatch, request, subscribeJournal } from "../../api/client";
import { recordDiagnostic } from "../../api/diagnostics";
import type { NativeReconcileReview, Page, ReconcileInput, ReconcileResult, RunChanges, UnknownAttempt } from "../../api/types";
import { t } from "../../i18n/execution";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Check, Form, Submit } from "../../ui/FormControls";
import { timestamp } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { ChangeSummary } from "../changes/ChangeSummary";
import { failure, id, projectPath, query, usePage, useRead, useWrite, type ApiRequest, type PanelContext } from "./shared";
import "./execution-recovery.css";

type Execution = Pick<UnknownAttempt, "project_id" | "id" | "state" | "process"> &
  Partial<Pick<UnknownAttempt, "actor_id" | "channel_id" | "task_id" | "turn_id">>;

type RecoveryProps = {
  attempt: Execution;
  load?: ApiRequest;
  label?: string;
  open?: boolean;
  onSettled: (receipt: ReconcileResult) => void;
};

export function resultText(receipt: ReconcileResult) {
  return receipt.attempt.state === "aborted_after_crash" ? t("已确认停止，未重发原消息。") : t("工作已中断，未重发原消息。");
}

export function readFailure(status?: number) {
  if (status === 401 || status === 403) return t("没有权限查看这次工作。");
  if (status === 404) return t("这次工作已无法访问，请在收件箱检查其他待办。");
  return t("暂时无法读取工作结果，请稍后重试。");
}

function ReviewChanges({ attempt, load }: { attempt: Execution; load: ApiRequest }) {
  const path = attempt.turn_id && attempt.channel_id && attempt.actor_id ?
    query(projectPath(attempt) + "/changes", { channel_id: attempt.channel_id, run_id: attempt.turn_id }) : undefined;
  const changes = useRead<Page<RunChanges>>({ request: load, revision: 0 }, path, true);
  const record = changes.data?.items?.find(item => item.run_id === attempt.turn_id && item.project_id === attempt.project_id &&
    item.channel_id === attempt.channel_id && item.task_id === (attempt.task_id ?? "") && item.member_id === attempt.actor_id &&
    item.attempt_id === (attempt.id === attempt.turn_id ? "" : attempt.id) && item.files?.length);
  if (changes.loading) return <p role="status">{t("正在检查结果…")}</p>;
  if (!record) return <p>{t("无法核实文件差异，请在原工作目录中检查当前文件。")}</p>;
  return <>
    <p>{t("下方是执行时记录的差异。请同时检查文件的当前内容。")}</p>
    <ChangeSummary run={record} />
  </>;
}

function reviewFrom(error: unknown) {
  const { status, problem } = failure(error);
  const review = problem?.native_review;
  if (status === 428 && review?.revision?.trim() && Array.isArray(review.paths) && review.paths.length &&
      Number.isSafeInteger(review.count) && review.count >= review.paths.length &&
      review.paths.every(path => typeof path === "string" && path && !/^(?:[/\\]|[a-z]:)|(?:^|[/\\])\.\.(?:[/\\]|$)/i.test(path))) return review;
}

export function ExecutionRecovery(props: RecoveryProps) {
  const { id, project_id, state, process } = props.attempt;
  if (state !== "unknown" && state !== "cancel_requested") return null;
  if (!id || !project_id || !process || !Number.isSafeInteger(process.pid) || process.pid <= 1 ||
      process.pid !== process.pgid || !process.started_at || !process.boot_id) {
    return <p>{t("暂时无法确认是否完成。请先检查已有结果，稍后在收件箱重试。")}</p>;
  }
  return <Confirmation key={JSON.stringify([project_id, id, state, process.pid, process.started_at, process.boot_id])} {...props} />;
}

function Confirmation({ attempt, label, load = request, open, onSettled }: RecoveryProps) {
  const [review, setReview] = useState<{ files: NativeReconcileReview; version: number }>();
  const [error, setError] = useState("");
  const path = projectPath(attempt) + "/attempts/" + id(attempt.id) + "/reconcile";
  const pending = useSyncExternalStore(subscribeJournal, () => readJournal()?.some(item => item.path === path && item.method === "POST"));
  const write = useWrite(load, () => {});
  const busy = write.busy || pending !== false;
  async function check(body: ReconcileInput) {
    if (busy) return;
    setError("");
    const receipt = await write.send<ReconcileResult>(path, "POST", body, result => {
      checkReconcileReceipt(path, body, result);
      return "";
    }, cause => {
      const files = reviewFrom(cause);
      if (files) {
        recordDiagnostic("files.changed");
        setReview(previous => ({ files, version: (previous?.version ?? 0) + 1 }));
        return;
      }
      setReview(undefined);
      const { status } = failure(cause);
      const unknown = cause instanceof ReconcileMismatch || status === 0;
      recordDiagnostic(unknown ? "execution.unknown" : "execution.failed");
      setError(unknown ? t("无法确认这次处理结果。请在收件箱核对原操作。") : status === 412 || status === 428 || status === 409 ?
        t("暂时无法确认工作已停止。请检查现有结果，稍后重新检查。") : readFailure(status));
    });
    if (receipt) {
      recordDiagnostic("execution.confirmed");
      onSettled(receipt);
    }
  }

  const title = label ?? (attempt.state === "cancel_requested" ? t("尚未确认是否已停止") : t("暂时无法确认是否完成"));
  return <Disclosure className="execution-recovery" variant="plain" open={open} label={title}>
    <section>
      <p>{t("系统会检查这次工作是否已停止。确认中断后将结束本次工作，排队的消息可能继续发送。不会重发原消息。")}</p>
      {review ? <Form key={review.version} onSubmit={data => {
        if (!data.has("reviewed")) return;
        return check({ process: attempt.process, mode: "secondary_write_hash_confirmed", native_revision: review.files.revision });
      }}>
        {review.version > 1 && <AlertBanner size="sm" variant="warning" title={t("文件在复核期间发生了变化，请重新检查。")} />}
        <h4>{t("有 {0} 项文件修改需要你确认", review.files.count)}</h4>
        <ul>{review.files.paths.map((file, index) => <li key={index}>{file}</li>)}</ul>
        {review.files.count > review.files.paths.length && <p>{t("以下仅列出前 {0} 项。请在原工作目录中核对全部修改。", review.files.paths.length)}</p>}
        <ReviewChanges attempt={attempt} load={load} />
        <p>{t("确认后将结束这次工作，保留当前文件，不会撤销或重做修改。")}</p>
        <Check name="reviewed" label={t("我已检查并接受当前文件修改")} required disabled={busy} />
        <div className="button-row">
          <Button type="button" variant="secondary" disabled={busy} onClick={() => setReview(undefined)}>{t("稍后处理")}</Button>
          <Submit label={t("确认并结束")} busy={busy} primary />
        </div>
      </Form> : <Button type="button" size="sm" variant="secondary" disabled={busy}
        onClick={() => void check({ process: attempt.process, mode: "one_click_no_write_ops" })}>
        {write.busy ? t("正在检查结果…") : t("检查结果")}
      </Button>}
      {pending === undefined ? <p role="alert">{t("无法读取此浏览器的待确认操作。请先恢复浏览器存储，再检查结果。")}</p> :
        pending && !write.busy ? <p role="status">{t("正在确认处理结果，请在收件箱查看。")}</p> :
        error && <AlertBanner size="sm" variant="danger" title={error} />}
    </section>
  </Disclosure>;
}

type InboxProps = Pick<PanelContext, "revision" | "attemptSubject"> & { load?: ApiRequest; onSettled?: () => void; onActive?: (active: boolean) => void };

export function ExecutionInbox({ revision, attemptSubject, onSettled, onActive, load = request }: InboxProps) {
  const [settled, setSettled] = useState<ReconcileResult[]>([]);
  const attempts = usePage<UnknownAttempt>({ request: load, revision: revision + settled.length, members: [] },
    "/api/v1/me/unknown-attempts", undefined, true);
  const waiting = attempts.data?.items.filter(item => (item.state === "unknown" || item.state === "cancel_requested") &&
    !settled.some(result => result.attempt.id === item.id && result.attempt.project_id === item.project_id));
  const active = !!(attempts.error || attempts.loading || attempts.before || waiting?.length || settled.length);
  useEffect(() => { onActive?.(active); }, [active, onActive]);
  if (!active) return null;
  return <section className="execution-inbox" aria-label={t("待确认的工作")}>
    {settled.map(item => <p key={item.attempt.id} role="status">{resultText(item)}</p>)}
    <Data {...attempts} label={t("待确认的工作")} error={attempts.error && readFailure(attempts.status)}>
      {waiting?.map(attempt => {
        const subject = attemptSubject?.(attempt);
        const name = [subject?.project, subject?.task ?? (attempt.task_id ? t("任务结果") : t("消息发送后的工作")), subject?.actor].filter(Boolean).join(" · ");
        return <article key={attempt.id} aria-label={name}>
          <h3>{name}</h3>
          {attempt.updated_at && <small>{timestamp(attempt.updated_at)}</small>}
          <ExecutionRecovery attempt={attempt} load={load} onSettled={receipt => {
            setSettled(items => [...items, receipt]);
            onSettled?.();
          }} />
        </article>;
      })}
      {attempts.controls}
    </Data>
  </section>;
}
