import { useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { ApiError, pendingWrites, subscribeJournal } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { Attempt, Task } from "../../api/types";
import { Data } from "../../ui/ReadState";
import { openDialogStep } from "../../ui/dialogStep";
import { formatDateTime } from "../../ui/format";
import { id, projectPath, type PanelContext, type Write } from "./shared";
import { runStates } from "./tasks";
import WorktreeDiscardDialog from "./WorktreeDiscardDialog";
import WorktreePublicationDialog from "./WorktreePublicationDialog";
import WorktreeReviewDialog from "./WorktreeReviewDialog";
import "./task-worktrees.css";

type Props = {
  task: Task;
  path: string;
  context: PanelContext;
  write: Write;
  refreshing: boolean;
  trigger: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
};

function attemptPath(attempt: Attempt) {
  return projectPath(attempt) + "/attempts/" + id(attempt.id);
}

export default function TaskWorktrees({ task, path, context, write, refreshing, trigger, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => openDialogStep(dialog.current!, trigger.current), [trigger]);
  const [retry, refresh] = useState(0);
  const revision = context.revision + retry;
  const attempts = useCatalog<Attempt>(path + "/attempts", revision, context.request);
  const loading = attempts.revision !== revision;
  const mismatch = attempts.data?.some(attempt => !attempt.id || attempt.project_id !== task.project_id ||
    attempt.channel_id !== task.channel_id || attempt.task_id !== task.id);
  const error = mismatch ? "执行记录与当前任务不符。" : attempts.error;
  const trees = mismatch ? undefined : attempts.data?.flatMap((attempt, index, all) =>
    attempt.worktree ? [{ attempt, round: all.length - index }] : []);
  const stale = loading || refreshing || !!error;
  const here = write.path && trees?.some(({ attempt }) => write.path?.startsWith(attemptPath(attempt) + "/"));

  return createPortal(<dialog ref={dialog} className="ui-dialog task-worktrees" aria-label="任务工作树"
    onCancel={event => { event.preventDefault(); if (!write.busy) onClose(); }}
    onKeyDown={event => { if (event.key === "Escape") event.stopPropagation(); }}
    onClick={event => { if (event.target === event.currentTarget && !write.busy) onClose(); }}>
    <header className="ui-dialog-header">
      <div><h2>任务工作树</h2><p>{task.title}</p></div>
      <button type="button" className="icon-button" aria-label="关闭任务工作树" disabled={write.busy} onClick={onClose}>
        <Icon name="close" size={16} />
      </button>
    </header>
    <div className="ui-dialog-body">
      {here && <div ref={context.feedbackSlot}>{!context.feedbackSlot && write.feedback}</div>}
      {loading && trees && <p role="status">正在刷新工作树…</p>}
      <Data data={trees} error={error} loading={loading} label="工作树" retry={() => refresh(n => n + 1)}
        empty="本任务暂无工作树。">
        {trees?.map(({ attempt, round }) => <WorktreeRow key={attempt.id} attempt={attempt} round={round} task={task} context={context}
          write={write} stale={stale} />)}
      </Data>
    </div>
  </dialog>, document.body);
}

type Action = { kind: "review" | "discard" | "publication"; trigger: HTMLButtonElement } | { kind: "release"; revision: number; updated: string };

function WorktreeRow({ attempt, round, task, context, write, stale }: {
  attempt: Attempt; round: number; task: Task; context: PanelContext; write: Write; stale: boolean;
}) {
  const taskTitle = task.title;
  const endpoint = attemptPath(attempt);
  const publication = endpoint + "/worktree/publication";
  const release = endpoint + "/release-worktree";
  const discard = endpoint + "/worktree/discard";
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().find(item =>
    item.method === "POST" && item.path.startsWith(endpoint + "/"))?.path);
  const [action, setAction] = useState<Action>();
  const [released, setReleased] = useState(false);
  const active = !released && attempt.worktree?.state === "active";
  const running = !["succeeded", "failed", "not_started", "aborted", "truncated", "failed_reconciled", "aborted_after_crash"].includes(attempt.state);
  const member = context.members.find(member => member.id === attempt.actor_id);
  const updated = formatDateTime(attempt.updated_at);
  const title = `第 ${round} 轮` + (member ? " · " + member.name : "");
  const blocked = context.readOnly || stale || running || !active;
  const confirming = action?.kind === "release" && action.revision === context.revision && action.updated === attempt.updated_at;
  const close = () => setAction(undefined);

  async function confirmRelease() {
    if (!confirming || blocked || write.busy || pending) return;
    const result = await write.send<Attempt>(release, "POST", null, receipt => {
      if (receipt?.id !== attempt.id || receipt.project_id !== attempt.project_id || receipt.channel_id !== attempt.channel_id ||
        receipt.task_id !== attempt.task_id || receipt.worktree?.state !== "released") {
        throw new ApiError(0, { code: "unavailable", message: "尚未收到本轮工作树已释放的回执。" });
      }
      return `“${taskTitle}” · ${title}，工作树已释放。`;
    });
    if (result) setReleased(true);
    close();
  }

  return <article aria-label={title + " · 执行 " + attempt.id}>
    <div className="task-worktree-heading">
      <strong>工作树 · {active ? running ? "使用中" : "已保留" : "已释放"}</strong>
      <span>{runStates[attempt.state]} · 任务版本 {attempt.task_revision}</span>
    </div>
    <p>{title} · <time dateTime={attempt.updated_at}>更新于 {updated}</time></p>
    <details><summary>执行标识</summary><code>{attempt.id}</code></details>
    <div className="button-row">
      {active && <button type="button" className="button-secondary" disabled={write.busy || stale}
        onClick={event => setAction({ kind: "review", trigger: event.currentTarget })}>查看本轮变更</button>}
      <button type="button" className="button-secondary" disabled={write.busy || stale}
        onClick={event => setAction({ kind: "publication", trigger: event.currentTarget })}>GitHub 发布</button>
      {!blocked && !confirming && <>
        <button type="button" className="button-ghost" disabled={write.busy || !!pending}
          onClick={() => setAction({ kind: "release", revision: context.revision, updated: attempt.updated_at })}>安全释放工作树</button>
        <button type="button" className="danger" disabled={write.busy || (!!pending && pending !== discard)}
          onClick={event => setAction({ kind: "discard", trigger: event.currentTarget })}>丢弃工作树 · 先核对范围</button>
      </>}
    </div>
    {confirming && !blocked && <>
      <p>检查通过后移除本轮工作树。若存在尚未合回的改动，将保留工作树。</p>
      <div className="button-row">
        <button type="button" disabled={write.busy} onClick={close}>取消</button>
        <button type="button" className="primary" disabled={write.busy || !!pending} onClick={confirmRelease}>确认安全释放</button>
      </div>
    </>}
    {pending && !write.busy && <p role="status">{pending === publication ? "发布结果待核对，请打开「GitHub 发布」。" :
      "本轮有写入尚未确认，请到「写入待确认」核对原请求。"}</p>}
    {action?.kind === "publication" && <WorktreePublicationDialog key={publication} endpoint={publication} treeID={attempt.id}
      attempt={attempt} task={task} identifier={title} context={context} write={write} stale={stale} pending={pending}
      trigger={action.trigger} onClose={close} />}
    {active && action?.kind === "review" && <WorktreeReviewDialog endpoint={endpoint} taskTitle={taskTitle}
      identifier={title} running={running} context={{ ...context, readOnly: blocked || (!!pending && pending !== endpoint + "/apply-worktree") }}
      write={write} trigger={action.trigger} onClose={close} />}
    {active && action?.kind === "discard" && <WorktreeDiscardDialog endpoint={discard} attempt={attempt} taskTitle={taskTitle} identifier={title}
      context={{ ...context, readOnly: blocked || (!!pending && pending !== discard) }} write={write} trigger={action.trigger}
      onClose={close} onReleased={() => setReleased(true)} />}
  </article>;
}
