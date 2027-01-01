import { errorMessage } from "../../i18n/remote";
import { t } from "../../i18n/tasks";
import { useEffect, useLayoutEffect, useId, useRef, useState, useSyncExternalStore } from "react";
import { createPortal } from "react-dom";
import { Badge } from "../../ui/Badge";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogExit } from "../../ui/Dialog";
import { Icon } from "../../Icon";
import { changeLabels, changeTones } from "../changes/Patch";
import { ApiError, canCheckLocalWrite, checkRemoteWrite, errorText, pendingWrites, query, subscribeJournal } from "../../api/client";
import type { WorktreeApplyInput, WorktreeApplyResult, WorktreePreview, WorktreeSyncInput, WorktreeSyncResult, WorktreeThreeWayPlan } from "../../api/types";
import { matchesSyncReceipt, type WorktreeCopy, type WorktreeOwner } from "../../api/worktrees";
import { failure, useRead, type PanelContext, type Write } from "./shared";
import { branchName, WorktreeConfirmation, type Confirmation } from "./WorktreeConfirmation";
import { WorktreePatchActions } from "./WorktreePatchActions";
import { WorktreeSyncPreview } from "./WorktreeSyncPreview";
import { useWorktreeFileDiff } from "./WorktreeFileDiff";
import "./worktree-review.css";

const conflictLabels: Record<string, Parameters<typeof t>[0]> = {
  content: "内容冲突",
  binary: "二进制冲突",
  modify_delete: "修改与删除冲突",
  rename_delete: "重命名与删除冲突",
  rename_rename: "重命名冲突",
  directory_rename: "目录重命名冲突",
  file_directory: "文件与目录冲突",
  submodule: "子模块冲突",
  mode: "文件模式冲突",
};
const previewInterval = 2000;

type Props = {
  tree: WorktreeCopy; owner: WorktreeOwner; onSyncFailure: () => void;
  taskTitle: string; identifier: string; endpoint: string; running: boolean; trigger: HTMLButtonElement;
  context: PanelContext; write: Write; onClose: () => void;
};
type Preview = { stamp?: number; fileRefresh?: number; data?: WorktreePreview; error?: string };

export default function WorktreeReviewDialog({ taskTitle, identifier, endpoint, tree, owner, onSyncFailure,
  running, context, write, trigger, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const layer = useDialogExit(onClose);
  const title = useId();
  const [preview, setPreview] = useState<Preview>({});
  const [refresh, setRefresh] = useState(0);
  const [chosen, setChosen] = useState<string>();
  const [{ starts: fileStarts, pinned }, setPage] = useState<{ starts: number[]; pinned?: string }>({ starts: [0] });
  const [saved, setSaved] = useState<Confirmation>();
  const [unresolved, setUnresolved] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation>();
  const [syncPreview, setSyncPreview] = useState<Preview | "submitting">();
  const submittingSync = syncPreview === "submitting";
  const [syncError, setSyncError] = useState<string>();
  const [applyError, setApplyError] = useState<string>();
  const [checkingReceipt, setCheckingReceipt] = useState(false);
  const [appliedBranch, setAppliedBranch] = useState<string>();
  const [chosenConflict, setChosenConflict] = useState<string>();
  const { request, revision } = context;
  const fileStart = fileStarts.at(-1) ?? 0;
  const stamp = revision + refresh;
  const paging = useRef(false);

  useEffect(() => {
    if (!paging.current || (!preview.data && !preview.error)) return;
    paging.current = false;
    dialog.current?.querySelector<HTMLElement>(".worktree-review-files button[aria-pressed=true], .worktree-review-file-pages button, .worktree-review-footer button")?.focus();
  }, [preview.data, preview.error]);

  function showFiles(starts: number[]) {
    paging.current = true;
    setChosen(undefined);
    setPreview({});
    setPage({ starts, pinned: pinned ?? preview.data?.revision });
  }

  useEffect(() => {
    if (submittingSync) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function read() {
      try {
        const path = query(endpoint + "/worktree", { start: fileStart || undefined, revision: pinned });
        const data = await request<WorktreePreview>(path, { signal: controller.signal });
        if (!data?.revision?.trim() || (data.files != null && !Array.isArray(data.files))) {
          throw new ApiError(0, { code: "unavailable", message: t("工作树版本或文件列表不完整，请重新读取变更。") });
        }
        if (pinned && data.revision !== pinned) {
          throw new ApiError(409, { code: "conflict", message: t("工作树版本已变化，请重新读取变更。") });
        }
        if (!controller.signal.aborted) setPreview({ stamp, fileRefresh: refresh, data });
        if (data.applied) return;
      } catch (error) {
        const text = errorMessage(failure(error).problem?.message || errorText(error));
        if (!controller.signal.aborted) setPreview(previous => ({ ...previous, stamp, error: text }));
      }
      if (running && !controller.signal.aborted) timer = setTimeout(read, previewInterval);
    }
    void read();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [endpoint, request, stamp, refresh, running, fileStart, pinned, submittingSync]);

  const current = preview.data;
  const files = current?.files ?? [];
  const selected = files.find(file => file.key === chosen) ?? files[0];
  const applied = appliedBranch !== undefined || current?.applied;
  const target = branchName(appliedBranch ?? current?.branch ?? "");
  const refreshing = preview.stamp !== stamp;
  const stale = !!preview.error || refreshing;
  const applyPath = endpoint + "/apply-worktree";
  const syncPath = endpoint + "/worktree/sync";
  const previous = useSyncExternalStore(subscribeJournal, () =>
    pendingWrites().find(entry => entry.path === applyPath && entry.method === "POST")?.key);
  const outstanding = !!previous && !write.busy && !applied;
  const reconcileNeeded = current?.reconcile_needed && !applied;
  const patchURL = !applied && !reconcileNeeded && (selected || fileStarts.length > 1) && current?.revision && !stale
    ? query(endpoint + "/worktree/patch", { revision: current.revision })
    : undefined;
  const matches = !!confirming && confirming.revision === current?.revision && confirming.source === current.branch;
  const canWrite = !submittingSync && !running && !context.readOnly && !!current?.branch?.trim() && !!current.revision?.trim() &&
    (!tree.sync || tree.sync.revision === current.revision) &&
    !!files.length && !stale && !applied && !reconcileNeeded && !outstanding && !unresolved;
  const canSync = canWrite && current?.sync_preview === true && !confirming;
  const syncing = canSync && syncPreview === preview;
  const canApply = canWrite && current?.apply_allowed && !syncing;
  const active = canApply && matches ? confirming : undefined;
  const mergePath = syncing || active?.mode === "three_way"
    ? query(endpoint + "/worktree/three-way", { revision: current?.revision }) : undefined;
  const { data: merge, error: mergeError } = useRead<WorktreeThreeWayPlan>(context, mergePath, true);
  const matchingPlan = merge && typeof merge.branch === "string" && branchName(merge.branch) === target &&
    typeof merge.version === "string" && merge.version.trim() ? merge : undefined;
  const mergeVersion = matchingPlan?.state === "ready" ? matchingPlan.version : undefined;
  const syncPlan = syncing && matchingPlan?.sync_allowed === true &&
    (matchingPlan.state === "ready" || matchingPlan.state === "unchanged") && !matchingPlan.paths?.length &&
    typeof matchingPlan.target_commit === "string" && matchingPlan.target_commit.trim() &&
    typeof matchingPlan.base_commit === "string" && matchingPlan.base_commit.trim() && matchingPlan.target_commit !== matchingPlan.base_commit &&
    (!tree.worktree?.base_commit || tree.worktree.base_commit === matchingPlan.base_commit) ? matchingPlan : undefined;
  const conflicts = merge?.state === "conflict" && Array.isArray(merge.paths) ? merge.paths : [];
  const selectedConflict = conflicts.find(file => file.key === chosenConflict) ?? conflicts[0];
  const diffPath = !applied && !reconcileNeeded && current?.revision ? selectedConflict && merge ?
    query(endpoint + "/worktree/three-way/diff", { revision: current.revision, version: merge.version, file: selectedConflict.key }) :
    selected && query(endpoint + "/worktree/file", { revision: current.revision, key: selected.key }) : undefined;
  const diff = useWorktreeFileDiff({ path: diffPath, file: selectedConflict ?? selected, conflict: !!selectedConflict,
    context: { ...context, revision: preview.fileRefresh ?? 0 } });
  const pending = previous ? pendingWrites().find(item => item.key === previous) : undefined;
  const pendingInput = pending?.body as WorktreeApplyInput | undefined;
  const recoverTarget = current && (current.applied || (current.apply_allowed && diff.ready)) && pending && !pending.worktreeBranch &&
    !pendingInput?.new_branch && pendingInput?.revision === current.revision;
  const reconcileRevision = (reconcileNeeded || recoverTarget) && !stale && !context.readOnly && target ? current.revision : undefined;
  const fields = active && (active.mode !== "three_way" || mergeVersion);
  const missing = fields ? [
    active.mode === "new_branch" && !active.branch.trim() && t("新分支名称"),
    !active.name.trim() && t("提交作者"), !active.email.trim() && t("作者邮箱"), !active.message.trim() && t("提交说明"),
  ].filter(Boolean) : [];
  const validConfirmation = fields && diff.ready && !missing.length && (active.mode !== "current" || !current?.current_blocked);
  const changed = confirming && current && !matches && !applied && !reconcileNeeded;

  useEffect(() => {
    if (applyError || syncError || write.busy || mergeError) {
      const stage = dialog.current?.querySelector(".worktree-review-stage");
      if (stage) stage.scrollTop = 0;
    }
  }, [applyError, syncError, write.busy, mergeError]);

  useLayoutEffect(() => {
    if (syncing) dialog.current?.querySelector<HTMLButtonElement>(".worktree-sync-back")?.focus();
    else if (syncPreview && !submittingSync) setSyncPreview(undefined);
  }, [syncing, syncPreview, submittingSync]);

  useEffect(() => {
    if (!changed) return;
    setSaved(confirming);
    setConfirming(undefined);
    setChosenConflict(undefined);
  }, [changed, confirming]);

  function update(value: Confirmation) {
    if (value.mode !== confirming?.mode) {
      setChosenConflict(undefined);
      setApplyError(undefined);
    }
    setConfirming(value);
  }

  function begin() {
    if (!current || !canApply || !diff.ready || write.busy) return;
    setSyncError(undefined);
    setApplyError(undefined);
    update({
      source: current.branch, revision: current.revision,
      mode: current.current_blocked ? "new_branch" : "current",
      branch: saved?.branch ?? current.suggested_branch ?? "",
      message: saved?.message ?? current.commit_message ?? "",
      name: saved?.name ?? current.commit_author?.name ?? "",
      email: saved?.email ?? current.commit_author?.email ?? "",
    });
    setSaved(undefined);
    requestAnimationFrame(() => dialog.current?.querySelector("select")?.focus());
  }

  function back() {
    if (write.busy) return;
    if (syncing) {
      setSyncPreview(undefined);
      setChosenConflict(undefined);
      requestAnimationFrame(() => dialog.current?.querySelector<HTMLButtonElement>(".worktree-begin-sync")?.focus());
      return;
    }
    setSaved(confirming);
    setConfirming(undefined);
    setChosenConflict(undefined);
    setApplyError(undefined);
    requestAnimationFrame(() => dialog.current?.querySelector<HTMLButtonElement>(".worktree-begin")?.focus());
  }

  function reload() {
    setSyncPreview(undefined);
    if (confirming) setSaved(confirming);
    setConfirming(undefined);
    setChosenConflict(undefined);
    setPage({ starts: [0] });
    setRefresh(value => value + 1);
  }

  async function synchronize() {
    if (!current || !syncPlan || !diff.ready || write.busy) return;
    const body: WorktreeSyncInput = { revision: current.revision, merge_version: syncPlan.version };
    const worktreeOwner = { ...owner, sync: { previous_tree_id: tree.id, target_commit: syncPlan.target_commit } };
    setSyncPreview("submitting");
    const result = await write.send<WorktreeSyncResult>(syncPath, "POST", body, {
      target: taskTitle + " · " + identifier, action: t("同步工作树"), worktreeOwner, syncRepositoryName: tree.name,
      receipt: receipt => {
        if (!matchesSyncReceipt(receipt, worktreeOwner, body.revision)) {
          throw new ApiError(0, { code: "unavailable", message: t("同步回执与原工作树不符，请到「收件箱」核对原请求。") });
        }
        return t("工作树已同步，原副本已保留。");
      },
    }, error => {
      setSyncError(errorMessage(failure(error).problem?.message || errorText(error)));
      reload();
      onSyncFailure();
    });
    if (result) layer.onDismiss();
  }

  function failed(error: unknown, mode: "confirm" | "reconcile") {
    const { status, problem } = failure(error);
    const reason = problem?.message ? errorMessage(problem.message) : errorText(error);
    const action = mode === "reconcile" ? t("核对原合回") : t("合回");
    if (status === 409 || status === 412 || status === 428) {
      setApplyError(problem?.message ? reason : (mode === "reconcile" ? t("合回状态已变化，正在重新读取回执。") : t("合回条件已变化。请重新核对当前变更。")));
      reload();
    } else if (!status || status >= 500) {
      setUnresolved(true);
      setApplyError(reason);
      reload();
    } else {
      setApplyError(t("{0}失败：{1}", action, reason));
    }
  }

  async function checkApply() {
    if (!pending || checkingReceipt || write.busy) return;
    setCheckingReceipt(true);
    setApplyError(undefined);
    try {
      const receipt = await checkRemoteWrite(pending, new AbortController().signal) as WorktreeApplyResult | undefined;
      if (!receipt) {
        setApplyError(t("原请求和当前待核对范围不符，请在「收件箱」核对原请求。"));
        return;
      }
      setAppliedBranch(receipt.branch);
      setUnresolved(false);
      setConfirming(undefined);
      setSaved(undefined);
    } catch {
      setApplyError(t("尚未确认合回结果。请重新读取变更并检查目标分支。"));
    } finally {
      setCheckingReceipt(false);
    }
  }

  async function apply(mode: "confirm" | "reconcile") {
    if (write.busy || checkingReceipt || context.readOnly) return;
    let body: WorktreeApplyInput;
    if (mode === "reconcile" && reconcileRevision) {
      const original = pendingWrites().find(item => item.path === applyPath && item.method === "POST");
      const input = original?.body as WorktreeApplyInput | undefined;
      if (original?.key !== previous || (original && (input?.revision !== reconcileRevision ||
        (original.worktreeBranch && original.worktreeBranch !== target) ||
        (input.new_branch && branchName(input.new_branch) !== target)))) {
        setApplyError(t("原请求和当前待核对范围不符，请在「收件箱」核对原请求。"));
        return;
      }
      body = input ?? { revision: reconcileRevision };
    } else if (mode === "confirm" && active && validConfirmation) {
      body = {
        revision: active.revision, mode: active.mode,
        new_branch: active.mode === "new_branch" ? active.branch.trim() : undefined,
        ...(active.mode === "three_way" ? { merge_version: mergeVersion } : {}),
        message: active.message.trim(),
        author: { name: active.name.trim(), email: active.email.trim() },
      };
    } else {
      return;
    }
    setApplyError(undefined);
    const result = await write.send<WorktreeApplyResult>(applyPath, "POST", body, {
      target: taskTitle + " · " + identifier, action: t("合回工作树"), worktreeBranch: body.new_branch ? undefined : target,
      receipt: receipt => {
        const expected = branchName(body.new_branch || target);
        if (receipt?.applied !== true || !receipt.branch?.trim() || branchName(receipt.branch) !== expected) {
          throw new ApiError(0, { code: "unavailable", message: t("尚未收到目标分支的最终合回回执。") });
        }
        return t("工作树已合回 {0}。", branchName(receipt.branch));
      },
    }, error => failed(error, mode));
    if (result?.applied) {
      setAppliedBranch(result.branch);
      setConfirming(undefined);
      setSaved(undefined);
      setUnresolved(false);
    }
  }

  return createPortal(<DialogSurface {...layer} ref={dialog} trigger={trigger} busy={write.busy || checkingReceipt}
    className="ui-dialog worktree-review worktree-review-task" aria-labelledby={title} data-receipt={!!(applied || reconcileNeeded)}
    onCancel={event => {
      if (!syncing) return;
      event.preventDefault();
      back();
    }}>
    <div className="worktree-review-layout">
      <header className="ui-dialog-header worktree-review-header">
        <div>
          <div className="worktree-review-title">
            <h2 id={title}>{t("审阅工作树变更")}</h2>
            <span>{taskTitle}</span><span>{identifier}</span>
            {running && !applied && !reconcileNeeded && <span role="status">{t("执行中，预览会更新")}</span>}
          </div>
          {!applied && (target || reconcileNeeded) && <p>
            {reconcileNeeded ? t("待核对目标分支") : t("源分支")} <code>{target || t("目标分支")}</code>
          </p>}
        </div>
        <Button type="button" variant="icon" aria-label={t("关闭审阅")} disabled={write.busy} onClick={layer.onDismiss}>
          <Icon name="close" size={16} />
        </Button>
      </header>
      <div className="worktree-review-body">
        {current && merge && selectedConflict ? <>
          <nav aria-label={t("冲突文件")} className="worktree-review-files">
            <h3>{t("冲突文件")}</h3>
            <ul>
              {conflicts.map(file => <li key={file.key}>
                <button type="button" aria-pressed={file === selectedConflict} onClick={() => setChosenConflict(file.key)}>
                  <span>{file.path}</span>{" "}
                  <Badge size="sm" tone="danger">{t(conflictLabels[file.type] ?? "冲突")}</Badge>
                </button>
              </li>)}
            </ul>
          </nav>
          {diff.content}
        </> : current && !applied && !reconcileNeeded && (files.length > 0 || fileStarts.length > 1) && <>
          <nav aria-label={t("变更文件")} className="worktree-review-files">
            <h3>{t("变更文件")}</h3>
            {chosen && selected && chosen !== selected.key && <p role="status">{t("已改为显示本页首个文件。")}</p>}
            <ul>
              {files.map(file => <li key={file.key}>
                <button type="button" aria-pressed={file === selected} onClick={() => setChosen(file.key)}>
                  <span>{file.path}</span>
                  <Badge size="sm" data-change={file.type} data-tone={changeTones[file.type]}>{changeLabels[file.type]}</Badge>
                </button>
              </li>)}
            </ul>
            {(fileStarts.length > 1 || !!current.next_file) && <div className="worktree-review-file-pages button-row">
              {fileStarts.length > 1 && <Button type="button" variant="ghost" size="xs" onClick={() => showFiles(fileStarts.slice(0, -1))}>{t("上一页文件")}</Button>}
              {current.next_file && !fileStarts.includes(current.next_file) ? <>
                <span className="muted">{t("还有其他变更")}</span>
                <Button type="button" variant="ghost" size="xs" onClick={() => {
                  const next = current.next_file;
                  if (next !== undefined) showFiles([...fileStarts, next]);
                }}>{t("下一页文件")}</Button>
              </> : null}
            </div>}
          </nav>
          {diff.content}
        </>}
        {!current && !preview.error && <p className="worktree-review-notice" role="status">{t("正在读取工作树变更…")}</p>}
        {current && files.length === 0 && !preview.error && !reconcileNeeded && !applied &&
          <EmptyState compact variant="no-results" className="worktree-review-notice" title={t("当前页没有文件变更。")} />}
      </div>
      <footer className="worktree-review-footer">
        <div className="worktree-review-stage">
          {refreshing && current && !submittingSync && <p role="status">{t("正在更新变更，仍显示上次预览…")}</p>}
          {preview.error && <p role="alert">{current ? t("变更更新失败，仍显示上次预览：") : t("读取工作树变更失败：")}{preview.error}</p>}
          {preview.error && !current && fileStarts.length > 1 &&
            <Button type="button" variant="link" onClick={() => showFiles(fileStarts.slice(0, -1))}>{t("上一页文件")}</Button>}
          {applied && <p role="status">{t("已合回 {0}。", target || t("目标分支"))}</p>}
          {(!applied || pending) && applyError && <p role="alert" data-pending={unresolved}>{applyError}</p>}
          {syncError && <p role="alert">{syncError}</p>}
          {checkingReceipt && <p role="status">{t("正在确认修改结果…")}</p>}
          {write.busy && <p role="status">{write.path === syncPath ? t("正在等待同步回执…") : t("正在等待合回回执…")}</p>}
          {reconcileNeeded && <p role="status">
            {!applyError && t("已确认的合回尚无最终回执。")}{!target ? t("缺少目标分支，请重新读取变更。") :
              context.readOnly ? t("请在可写状态下核对。") : t("核对可能继续写入原目标分支，或创建原定的新分支。")}
          </p>}
          {recoverTarget && reconcileRevision && <p role="status">
            {t("原请求缺少目标分支记录。核对将沿用原请求标识，可能继续写入")} <code>{target}</code>{t("。")}
          </p>}
          {!applied && !reconcileNeeded && !recoverTarget && !write.busy && (unresolved || outstanding) && <p role="status">
            {t("合回结果待核对。请重新读取变更，或到「收件箱」核对原请求。")}
          </p>}
          {canApply && !active && saved && <p role="status">
            {saved.revision !== current?.revision || saved.source !== current?.branch || applyError ?
              t("原确认已失效。填写内容仍保留，请核对最新差异后重新选择合回方式。") : t("已返回审阅，填写内容保留到关窗。")}
          </p>}
          {canApply && !active && current?.current_blocked && <p className="worktree-blocked">{current.current_blocked}</p>}
          {active && <WorktreeConfirmation value={active} update={update} blocked={current?.current_blocked}
            busy={write.busy} ready={!!mergeVersion} merge={merge} error={mergeError} />}
          {syncing && <WorktreeSyncPreview plan={merge} branch={target} error={mergeError} ready={!!syncPlan} />}
          {current && !submittingSync && !syncing && !canApply && !applied && !reconcileNeeded && !outstanding && !unresolved &&
            (current.apply_reason || !!files.length) && !stale &&
            <p>{current.apply_reason || (context.readOnly ? t("当前为只读，不能合回。") :
              running ? t("执行结束后可确认是否合回。") : t("当前变更暂不能合回。"))}</p>}
        </div>
        <div className="worktree-review-actions">
          <div className="worktree-read-actions">
            <Button type="button" variant="ghost" onClick={reload} disabled={checkingReceipt || write.busy || refreshing}>{t("重新读取变更")}</Button>
            {pending && canCheckLocalWrite(pending) && (pending.worktreeBranch || pendingInput?.new_branch) &&
              <Button type="button" variant="secondary" disabled={checkingReceipt || write.busy} onClick={() => void checkApply()}>{t("仅查看合回结果")}</Button>}
            {patchURL && <WorktreePatchActions key={patchURL} url={patchURL} />}
          </div>
          {reconcileRevision && <Button type="button" variant="primary" onClick={() => void apply("reconcile")} disabled={write.busy || checkingReceipt}>
            {write.busy ? t("正在核对…") : t("核对并完成原合回")}
          </Button>}
          {syncing ? <div className="worktree-write-actions">
            <Button type="button" variant="secondary" className="worktree-sync-back" onClick={back} disabled={write.busy}>{t("返回审阅")}</Button>
            {syncPlan && <Button type="button" variant="primary" disabled={write.busy || !diff.ready}
              onClick={() => void synchronize()}>{t("确认同步")}</Button>}
          </div> : active ? <div className="worktree-write-actions">
            {missing.length > 0 && <small>{t("请填写{0}", missing.join(t("、")))}</small>}
            <Button type="button" variant="secondary" onClick={back} disabled={write.busy}>{t("返回审阅")}</Button>
            <Button type="button" variant="primary" onClick={() => void apply("confirm")} disabled={write.busy || !validConfirmation}>
              {write.busy ? t("正在合回…") : t("确认合回")}
            </Button>
          </div> : (canSync || canApply) && <div className="worktree-write-actions">
            {canSync && <Button type="button" variant="secondary" className="worktree-begin-sync" disabled={write.busy || !diff.ready}
              onClick={() => { setApplyError(undefined); setSyncError(undefined); setSyncPreview(preview); }}>{t("预览同步")}</Button>}
            {canApply && <Button type="button" variant="primary" className="worktree-begin" disabled={write.busy || !diff.ready} onClick={begin}>
              {t("选择合回方式")}
            </Button>}
          </div>}
        </div>
      </footer>
    </div>
  </DialogSurface>, document.body);
}
