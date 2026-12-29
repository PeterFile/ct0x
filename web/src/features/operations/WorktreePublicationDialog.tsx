import { t } from "../../i18n/tasks";
import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ApiError, dismissWrite, pendingWrites, query } from "../../api/client";
import {
  matchesPreview, matchesPublicationReceipt, publicationActions, remoteAction, validPublication,
  type Publication, type PublicationAction, type RemoteAction,
} from "../../api/publication";
import type { Attempt, Task, WorktreePreview } from "../../api/types";
import type { WorktreeCopy } from "../../api/worktrees";
import { AlertBanner } from "../../ui/Alert";
import { Data } from "../../ui/ReadState";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { formatDateTime } from "../../ui/format";
import { useRead, type PanelContext, type Write } from "./shared";
import "./worktree-publication.css";

type Props = {
  repositories: ReadonlyMap<string, string>;
  tree: WorktreeCopy;
  endpoint: string; attempt: Attempt; task: Task; identifier: string; context: PanelContext;
  write: Write; stale: boolean; pending?: string; trigger: HTMLButtonElement; onClose: () => void;
};

const stateLabels = { ready: "尚未发布", pending: "等待核对", uncertain: "结果待核对", failed: "操作失败", succeeded: "已完成" } as const;
const prLabels = { OPEN: "开放中", MERGED: "已合并", CLOSED: "已关闭" } as const;
const ciLabels = { SUCCESS: "通过", FAILURE: "失败", PENDING: "进行中", EXPECTED: "等待开始", ERROR: "出错", NONE: "无检查" } as const;
const reviewLabels = { APPROVED: "已批准", CHANGES_REQUESTED: "要求修改", REVIEW_REQUIRED: "等待评审", NONE: "无评审结论" } as const;
const mergeLabels = {
  BEHIND: "落后于目标分支", BLOCKED: "受限制", CLEAN: "无冲突", DIRTY: "有冲突", DRAFT: "草稿", HAS_HOOKS: "有合并钩子",
  UNKNOWN: "未知", UNSTABLE: "检查未通过",
} as const;
const methods = { MERGE: "创建合并提交", SQUASH: "压缩提交", REBASE: "变基合并" } as const;
const headings = { push: "核对推送范围", create: "核对 PR 信息", merge: "核对合并范围" } as const;
const consequences = {
  push: "将本轮提交推送到远端任务分支。已有 PR 会同步更新。",
  create: "将在 GitHub 上创建正式 PR，使用下方标题和目标分支。",
  merge: "将直接更新远端目标分支。合并后若要撤销，需要另行提交回退变更。",
} as const;

function label(labels: Record<string, Parameters<typeof t>[0]>, value?: string) {
  return value && Object.hasOwn(labels, value) ? t(labels[value]) : t("未知");
}

function PublicationDetails({ value: p, action }: { value: Publication; action?: RemoteAction }) {
  return <dl>
    <dt>{t("仓库")}</dt><dd>{p.repository}</dd>
    <dt>{t("任务分支")}</dt><dd><code>{p.branch}</code></dd>
    <dt>{t("目标分支")}</dt><dd><code>{p.base}</code></dd>
    <dt>{t("提交")}</dt><dd><code>{p.head}</code></dd>
    {p.remote_head && p.remote_head !== p.head && <><dt>{t("远端提交")}</dt><dd><code>{p.remote_head}</code></dd></>}
    {action && p.remote_base && <><dt>{t("目标提交")}</dt><dd><code>{p.remote_base}</code></dd></>}
    {action === "create" && <><dt>{t("PR 标题")}</dt><dd>{p.title}</dd></>}
    {p.pr_state && <>
      <dt>PR</dt><dd><a href={`https://github.com/${p.repository}/pull/${p.pull_request}`} target="_blank"
        rel="noopener noreferrer">#{p.pull_request}</a> · {p.pr_state === "OPEN" && p.merge_state === "DRAFT" ? t("草稿") : t(prLabels[p.pr_state])}</dd>
      {action !== "push" && <>
        <dt>CI</dt><dd>{label(ciLabels, p.ci)}</dd>
        <dt>{t("评审")}</dt><dd>{label(reviewLabels, p.review)} · {t("未解决讨论 {0} 项", p.unresolved)}</dd>
        {p.pr_state === "OPEN" && <><dt>{t("合并状态")}</dt><dd>{label(mergeLabels, p.merge_state)}</dd></>}
        {action === "merge" && <><dt>{t("合并方式")}</dt><dd>{label(methods, p.merge_method)}</dd></>}
      </>}
    </>}
    {!action && p.status !== "ready" && p.updated_at && <><dt>{t("上次更新")}</dt><dd><time dateTime={p.updated_at}>{formatDateTime(p.updated_at)}</time></dd></>}
  </dl>;
}

export default function WorktreePublicationDialog({ endpoint: worktreePath, tree, repositories, attempt, task, identifier, context, write, stale, pending, trigger, onClose }: Props) {
  const { id: treeID, sync } = tree;
  const endpoint = worktreePath + "/publication";
  const dialog = useDialogExit(onClose);
  const cancel = useRef<HTMLButtonElement>(null);
  const primary = useRef<HTMLButtonElement>(null);
  const returning = useRef(false);
  const [selected, setSelected] = useState<{ action: RemoteAction; snapshot: Publication; revision: number }>();
  const [submitted, setSubmitted] = useState<PublicationAction>();
  const read = useRead<Publication>(context, endpoint, "retain");
  const snapshot = validPublication(read.data, attempt) && (read.data.attempt_id === treeID ? read.data.task_revision === attempt.task_revision :
    !tree.copy && !tree.repository_id || repositories.get(read.data.attempt_id) === repositories.get(treeID))
    ? read.data : undefined;
  const readError = read.error || (!read.loading && !snapshot ? t("发布记录与当前任务不符，请重新读取。") : undefined);
  const current = tree.current && task.status === "completed" && task.completed_attempt_id === attempt.id &&
    task.revision === attempt.task_revision && attempt.state === "succeeded";
  const outstanding = pending === endpoint && !write.busy;
  const blocked = !!context.readOnly || stale || !!readError || read.loading || write.busy || !!pending && pending !== endpoint;
  const uncertain = outstanding || snapshot?.status === "pending" || snapshot?.status === "uncertain";
  const previousTree = snapshot && snapshot.attempt_id !== treeID;
  const sameBase = sync && previousTree && snapshot.status === "succeeded" && snapshot.task_revision === attempt.task_revision &&
    snapshot.head === sync.target_commit && snapshot.published_head === snapshot.head && snapshot.remote_head === snapshot.head;
  const syncedHead = sameBase && snapshot.published_head_tree_id === treeID && snapshot.branch === "worktree/" + task.id &&
    snapshot.repository_id && snapshot.parent && snapshot.version > 0 && (!snapshot.pull_request || snapshot.pr_state === "OPEN");
  const candidate = current && snapshot && !uncertain && (!snapshot.published_head_tree_id || syncedHead) &&
    (!sync || previousTree || snapshot.revision === sync.revision) ? remoteAction(snapshot, treeID) : undefined;
  const checkChanges = sync && previousTree && candidate === "push";
  const changes = useRead<WorktreePreview>(context, checkChanges && sameBase
    ? query(worktreePath, { revision: sync.revision }) : undefined, true);
  const newChanges = checkChanges && sameBase &&
    changes.data?.revision === sync.revision && (changes.data.applied || changes.data.apply_allowed && !!changes.data.files?.length);
  const next = !checkChanges || newChanges ? candidate : undefined;
  const action = selected && selected.snapshot === snapshot && selected.revision === context.revision && !blocked &&
    selected.action === next ? selected.action : undefined;
  const preview = useRead<unknown>(context, action ? query(endpoint, { action }) : undefined, true);
  const confirmation = snapshot && action && matchesPreview(preview.data, action, snapshot, attempt, treeID) &&
    (!checkChanges || preview.data.revision === sync.revision && preview.data.parent === snapshot.head) ? preview.data : undefined;
  const previewError = preview.error || (!preview.loading && !confirmation ? t("仓库、分支或提交已变化，请取消并重新读取发布记录。") : undefined);
  const canRefresh = snapshot && snapshot.version > 0 && snapshot.status !== "ready";
  const feedback = submitted && write.path === endpoint && !action &&
    (!write.confirmed || submitted === "import" || readError || read.loading) && write.feedback;

  useLayoutEffect(() => {
    if (action) cancel.current?.focus();
    else if (selected) setSelected(undefined);
    else if (returning.current) {
      returning.current = false;
      primary.current?.focus();
    }
  }, [action, selected]);

  function back() {
    if (write.busy) return;
    if (action) {
      returning.current = true;
      setSelected(undefined);
    } else dialog.onDismiss();
  }

  async function send(operation: PublicationAction) {
    if (!snapshot || blocked) return;
    const remote = operation !== "refresh" && operation !== "import";
    if (remote && (!confirmation || operation !== action) || operation === "import" && uncertain) return;
    const target = confirmation ?? snapshot;
    const previous = pendingWrites().filter(item => item.path === endpoint && item.method === "POST");
    if (previous.length && operation !== "refresh") return;
    const body = remote ? { action: operation, confirmation: confirmation?.confirmation } : { action: operation };
    const matches = (value: unknown) => matchesPublicationReceipt(value, operation, target, attempt);
    setSelected(undefined);
    setSubmitted(operation);
    const result = await write.send<Publication>(endpoint, "POST", body, {
      target: target.repository, action: publicationActions[operation], confirmReceipt: matches,
      receipt: value => {
        if (!matches(value)) throw new ApiError(0, { code: "unavailable", message: t("发布回执与所选版本不符，请核对 GitHub 状态。") });
        if (value.status !== "succeeded") {
          throw new ApiError(409, { code: "conflict", message: value.message || t(stateLabels[value.status]) });
        }
        return operation === "import" ? t("已导回 {0} 条新评论。", value.imported) : t("{0}成功。", publicationActions[operation]);
      },
    }, read.retry);
    if (result && operation === "refresh") previous.forEach(item => dismissWrite(item.key));
  }

  return createPortal(<Dialog {...dialog} className="worktree-publication" aria-label={t("GitHub 发布")}
    trigger={trigger} busy={write.busy} onDismiss={back} title={action ? t(headings[action]) : t("GitHub 发布")}
    closeLabel={action ? t("返回发布记录") : t("关闭 GitHub 发布")}
    footer={(feedback || action || snapshot) && <>
      {feedback}
      {action ? <div key="preview" className="button-row">
        <Button size="sm" ref={cancel} variant="secondary" onClick={back}>{t("取消")}</Button>
        {confirmation && <Button size="sm" variant={action === "merge" ? "destructive" : "primary"} onClick={() => void send(action)}>
          {t("确认{0}", publicationActions[action])}
        </Button>}
      </div> : snapshot && <div className="button-row">
        <Button size="sm" variant="ghost" className="publication-reload" disabled={read.loading || write.busy}
          onClick={() => { setSubmitted(undefined); read.retry(); }}>{t("重新读取记录")}</Button>
        {canRefresh && <Button size="sm" variant="secondary" disabled={blocked}
          onClick={() => void send("refresh")}>{publicationActions.refresh}</Button>}
        {snapshot.pull_request && <Button size="sm" variant="secondary" disabled={blocked || uncertain}
          onClick={() => void send("import")}>{publicationActions.import}</Button>}
        {next && <Button size="sm" ref={primary} disabled={blocked}
          onClick={() => { write.dismiss(); setSelected({ action: next, snapshot, revision: context.revision }); }}>
          {publicationActions[next]}
        </Button>}
      </div>}
    </>}>
    <p className="publication-title"><strong>{confirmation?.title ?? (!previousTree && snapshot ? snapshot.title : task.title)}</strong>
      <span>{identifier} · {t("任务版本 {0}", attempt.task_revision)}</span></p>
    {action ? <Data data={confirmation} error={previewError} loading={preview.loading} label={t("操作预览")}>
      {confirmation && <><p>{t(consequences[action])}</p><PublicationDetails value={confirmation} action={action} /></>}
    </Data> : <Data data={snapshot} error={readError} loading={read.loading} label={t("发布记录")} retry={read.retry}>
      {snapshot && <>
        {syncedHead ? <p role="status">{t("当前副本已同步到已发布的提交，沿用原任务分支。PR 状态以 GitHub 为准。")}</p> :
          previousTree && <p role="status">{t("以下是同一仓库其他工作树的发布记录，对应任务版本 {0}。", snapshot.task_revision)}</p>}
        {checkChanges && (changes.loading ? <p role="status">{t("正在核对同步后的变更…")}</p> :
          changes.error ? <AlertBanner size="sm" variant="danger" title={changes.error} action={{ label: t("重试读取变更"), onClick: changes.retry }} /> :
          !newChanges && <p>{t("尚未核实当前副本的发布条件，请刷新 GitHub 状态。")}</p>)}
        <p role="status" className="publication-state">{snapshot.action && publicationActions[snapshot.action] + " · "}{t(stateLabels[snapshot.status])}</p>
        {snapshot.message && !feedback && <p role="alert">{snapshot.message}</p>}
        <PublicationDetails value={snapshot} />
        {snapshot.pull_request && <p>{t("导回的外部评论会作为资料保存在任务中，不会触发执行。")}</p>}
        {!current && <p>{t("仅当前已完成的执行可以发布变更。")}</p>}
        {outstanding && <p role="alert">{canRefresh ? t("有操作尚未确认，请刷新 GitHub 状态核对。") :
          t("请重新读取发布记录。若仍未发布，请先核对远端，再到「写入待确认」清除记录。")}</p>}
        {snapshot.pr_state === "OPEN" && current && !next && !uncertain && <p>{t("暂不能合并。请核对提交、CI、评审与仓库限制，再刷新 GitHub 状态。")}</p>}
        {read.loading && <p role="status">{t("正在更新发布记录…")}</p>}
      </>}
    </Data>}
  </Dialog>, document.body);
}
