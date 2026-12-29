import { t } from "../../i18n/tasks";
import { useState, useSyncExternalStore, type RefObject } from "react";
import { createPortal } from "react-dom";
import { ApiError, pendingWrites, subscribeJournal } from "../../api/client";
import { useCatalog } from "../../api/queries";
import type { Attempt, Task, WorktreeDiscardInput } from "../../api/types";
import { matchesOwner, releasedWorktree, worktreeCopies, worktreeOwner, type WorktreeCopy } from "../../api/worktrees";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { Data } from "../../ui/ReadState";
import { Dialog, useDialogEntry, useDialogExit } from "../../ui/Dialog";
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

type Entry = { attempt: Attempt; round: number; tree: WorktreeCopy };

const copyNames = { original: "原始副本", current: "当前副本", superseded: "历史副本", pending: "待确认副本" } as const;

function taskTrees(task: Task, attempts: Attempt[]) {
  const rows: Entry[] = [];
  const repositories = new Map<string, string>();
  const selected = task.repository_ids ?? [];
  const owners = new Set(attempts.map(attempt => attempt.id));
  if (owners.size !== attempts.length) return;
  for (const [index, attempt] of attempts.entries()) {
    if (!attempt.id || attempt.project_id !== task.project_id || attempt.channel_id !== task.channel_id ||
        attempt.task_id !== task.id) return;
    const copies = worktreeCopies(attempt);
    if (!copies) return;
    const round = attempts.length - index;
    const trees = attempt.repository_worktrees ?? [];
    if (trees.some((tree, i) => tree.repository_id !== selected[i]) || selected.length && copies.some(tree => !tree.repository_id)) return;
    for (const tree of copies) {
      if (repositories.has(tree.id) || tree.id !== attempt.id && owners.has(tree.id)) return;
      repositories.set(tree.id, tree.repository_id || task.project_id);
      rows.push({ attempt, round, tree });
    }
    for (const repository_id of selected.slice(trees.length)) {
      rows.push({ attempt, round, tree: { id: "", repository_id, name: repository_id, worktree: null, current: false } });
    }
  }
  return { rows, repositories };
}

export default function TaskWorktrees({ task, path, context, write, refreshing, trigger, onClose }: Props) {
  const dialog = useDialogExit(onClose);
  const [retry, refresh] = useState(0);
  const revision = context.revision + retry;
  const attempts = useCatalog<Attempt>(path + "/attempts", revision, context.request);
  const loading = attempts.revision !== revision;
  const trees = attempts.data && taskTrees(task, attempts.data);
  const error = attempts.data && !trees ? t("执行记录与当前任务不符。") : attempts.error;
  const stale = loading || refreshing || !!error;

  return createPortal(<Dialog {...dialog} trigger={trigger.current} className="task-worktrees" busy={write.busy}
    title={t("任务工作树")} description={task.title} closeLabel={t("关闭任务工作树")}>
    {loading && trees && <p role="status">{t("正在刷新工作树…")}</p>}
    <Data data={trees?.rows} error={error} loading={loading} label={t("工作树")} retry={() => refresh(n => n + 1)}
      empty={t("本任务暂无工作树。")}>
      {trees?.rows.map(entry => <WorktreeRow key={JSON.stringify([entry.attempt.id, entry.tree.repository_id, entry.tree.id])}
        {...entry} repositories={trees.repositories} task={task} context={context} write={write} stale={stale}
          refresh={() => refresh(n => n + 1)} />)}
    </Data>
  </Dialog>, document.body);
}

type Action = { kind: "review" | "discard" | "publication"; trigger: HTMLButtonElement } | { kind: "release"; revision: number; updated: string };

function WorktreeRow({ attempt, tree, round, repositories, task, context, write, stale, refresh }: Entry & {
  repositories: ReadonlyMap<string, string>; task: Task; context: PanelContext; write: Write; stale: boolean;
  refresh: () => void;
}) {
  const taskTitle = task.title;
  const endpoint = projectPath(attempt) + "/attempts/" + id(tree.id);
  const publication = endpoint + "/worktree/publication";
  const release = endpoint + "/release-worktree";
  const discard = endpoint + "/worktree/discard";
  const pending = useSyncExternalStore(subscribeJournal, () => pendingWrites().find(item =>
    item.method === "POST" && (item.path.startsWith(endpoint + "/") ||
      tree.current && item.worktreeOwner?.sync && matchesOwner(attempt, item.worktreeOwner) &&
      item.worktreeOwner.repository_id === (tree.repository_id || attempt.project_id)))?.path);
  const [action, setAction, actionKey] = useDialogEntry<Action>();
  const [released, setReleased] = useState(false);
  const active = !released && tree.worktree?.state === "active";
  const running = !["succeeded", "failed", "not_started", "aborted", "truncated", "failed_reconciled", "aborted_after_crash"].includes(attempt.state);
  const member = context.members.find(member => member.id === attempt.actor_id);
  const updated = formatDateTime(attempt.updated_at);
  const copy = tree.copy && t(copyNames[tree.copy]);
  const base = tree.sync?.target_commit ?? tree.worktree?.base_commit;
  const title = [t("第 {0} 轮", round), tree.name, member?.name, copy, copy && base?.slice(0, 10)].filter(Boolean).join(" · ");
  const byline = [t("第 {0} 轮", round), member?.name].filter(Boolean).join(" · ");
  const blocked = context.readOnly || stale || running || !active;
  const confirming = action?.kind === "release" && action.revision === context.revision && action.updated === attempt.updated_at;
  const close = () => setAction(undefined);

  async function removeTree(body: WorktreeDiscardInput | null, onError?: (error: unknown) => void) {
    if (blocked || write.busy || (body ? action?.kind !== "discard" || pending && pending !== discard : !confirming || pending)) return;
    const owner = tree.repository_id || tree.copy ? worktreeOwner(attempt, tree) : undefined;
    const result = await write.send<Attempt>(body ? discard : release, "POST", body, {
      target: taskTitle + " · " + title, action: body ? t("丢弃工作树") : t("安全释放工作树"), worktreeOwner: owner,
      receipt: receipt => {
        if (!releasedWorktree(receipt, tree.id, owner ?? attempt)) {
          throw new ApiError(0, { code: "unavailable", message: t("尚未收到本轮工作树已释放的回执。") });
        }
        return body ? t("更新于 {0}，本轮工作树已丢弃。", updated) : t("工作树已释放。");
      },
    }, onError);
    if (result) setReleased(true);
    if (result || !body) close();
  }

  if (!tree.worktree) return <article aria-label={title}>
    <div className="task-worktree-heading"><strong>{tree.name} {t("· 尚未创建")}</strong><span>{runStates[attempt.state]}</span></div>
    <p>{byline}</p>
  </article>;
  return <article aria-label={t("{0} · 执行 {1}", title, attempt.id)}>
    <div className="task-worktree-heading">
      <strong>{tree.name || t("工作树")} · {copy && copy + " · "}{active ? running ? t("使用中") : t("已保留") : t("已释放")}</strong>
      <span>{runStates[attempt.state]} · {t("任务版本 {0}", attempt.task_revision)}</span>
    </div>
    <p>{byline}{copy && base && <> · {t("基线")} <code>{base.slice(0, 10)}</code></>} · <time dateTime={attempt.updated_at}>{t("更新于 {0}", updated)}</time></p>
    {active && tree.copy === "pending" && <p role="status">{t("同步尚未确认。请在「写入待确认」重试原请求，或核对后清理此副本。")}</p>}
    <Disclosure label={t("执行标识")}>
      <div>{t("执行")} <code>{attempt.id}</code></div>
      {tree.repository_id && <><div>{t("仓库")} <code>{tree.repository_id}</code></div><div>{t("工作树")} <code>{tree.id}</code></div></>}
    </Disclosure>
    {write.path?.startsWith(endpoint + "/") && <div ref={context.feedbackSlot}>{!context.feedbackSlot && write.feedback}</div>}
    <div className="button-row">
      {active && tree.copy !== "pending" && <Button type="button" variant="secondary" disabled={write.busy || stale}
        onClick={event => setAction({ kind: "review", trigger: event.currentTarget })}>{t("查看本轮变更")}</Button>}
      {tree.copy !== "pending" && <Button type="button" variant="secondary" disabled={write.busy || stale}
        onClick={event => setAction({ kind: "publication", trigger: event.currentTarget })}>{t("GitHub 发布")}</Button>}
      {!blocked && !confirming && <>
        <Button type="button" variant="ghost" disabled={write.busy || !!pending}
          onClick={() => setAction({ kind: "release", revision: context.revision, updated: attempt.updated_at })}>{t("安全释放工作树")}</Button>
        <Button type="button" variant="destructive" className="task-worktree-discard" disabled={write.busy || (!!pending && pending !== discard)}
          onClick={event => setAction({ kind: "discard", trigger: event.currentTarget })}>{t("丢弃工作树 · 先核对范围")}</Button>
      </>}
    </div>
    {confirming && !blocked && <>
      <p>{t("检查通过后移除本轮工作树。若存在尚未合回的改动，将保留工作树。")}</p>
      <div className="button-row">
        <Button variant="secondary" type="button" disabled={write.busy} onClick={close}>{t("取消")}</Button>
        <Button type="button" variant="primary" disabled={write.busy || !!pending} onClick={() => void removeTree(null)}>{t("确认安全释放")}</Button>
      </div>
    </>}
    {pending && !write.busy && <p role="status">{pending === publication ? t("发布结果待核对，请打开「GitHub 发布」。") :
      t("本轮有写入尚未确认，请到「写入待确认」核对原请求。")}</p>}
    {action?.kind === "publication" && <WorktreePublicationDialog key={publication + ":" + actionKey} endpoint={endpoint + "/worktree"}
      repositories={repositories} tree={tree}
      attempt={attempt} task={task} identifier={title} context={context} write={write} stale={stale} pending={pending}
      trigger={action.trigger} onClose={close} />}
    {active && action?.kind === "review" && <WorktreeReviewDialog key={actionKey} endpoint={endpoint} taskTitle={taskTitle}
      tree={tree} owner={worktreeOwner(attempt, tree)} onSyncFailure={refresh}
      identifier={title} running={running} context={{ ...context, readOnly: !tree.current || blocked || (!!pending && pending !== endpoint + "/apply-worktree") }}
      write={write} trigger={action.trigger} onClose={close} />}
    {active && action?.kind === "discard" && <WorktreeDiscardDialog key={actionKey} endpoint={discard} attempt={attempt} taskTitle={taskTitle} identifier={title}
      context={{ ...context, readOnly: blocked || (!!pending && pending !== discard) }} write={write} trigger={action.trigger}
      onClose={close} onDiscard={removeTree} />}
  </article>;
}
