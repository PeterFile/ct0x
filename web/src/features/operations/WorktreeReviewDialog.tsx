import { useEffect, useId, useRef, useState, useSyncExternalStore } from "react";
import { Icon } from "../../Icon";
import { changeLabels } from "../changes/Patch";
import { ApiError, pendingWrites, query, subscribeJournal } from "../../api/client";
import type { WorktreeApplyInput, WorktreeApplyResult, WorktreePreview, WorktreeThreeWayPlan } from "../../api/types";
import { errorText, failure, type PanelContext, type Write } from "./shared";
import { branchName, WorktreeConfirmation, type Confirmation } from "./WorktreeConfirmation";
import { WorktreePatchActions } from "./WorktreePatchActions";
import { WorktreeFileDiff } from "./WorktreeFileDiff";
import "./worktree-review.css";

const conflictLabels: Record<string, string> = {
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

type Props = { taskTitle: string; endpoint: string; running: boolean; context: PanelContext; write: Write; onClose: () => void };
type Preview = { refreshing?: boolean; data?: WorktreePreview; error?: string };
type MergePreview = { path: string; data: WorktreeThreeWayPlan; error?: never } | { path: string; data?: never; error: string };

export default function WorktreeReviewDialog({ taskTitle, endpoint, running, context, write, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const title = useId();
  const [preview, setPreview] = useState<Preview>({});
  const [refresh, setRefresh] = useState(0);
  const [chosen, setChosen] = useState<string>();
  const [fileStarts, setFileStarts] = useState([0]);
  const [saved, setSaved] = useState<Confirmation>();
  const [unresolved, setUnresolved] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation>();
  const [applyError, setApplyError] = useState<string>();
  const [appliedBranch, setAppliedBranch] = useState<string>();
  const [mergePreview, setMergePreview] = useState<MergePreview>();
  const [chosenConflict, setChosenConflict] = useState<string>();
  const { request, revision } = context;
  const fileStart = fileStarts.at(-1) ?? 0;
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
    setFileStarts(starts);
  }

  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function read() {
      try {
        const data = await request<WorktreePreview>(query(endpoint + "/worktree", { start: fileStart || undefined }), { signal: controller.signal });
        if (!controller.signal.aborted) setPreview({ data });
        if (data.applied) return;
      } catch (error) {
        if (!controller.signal.aborted) setPreview(previous => ({ data: previous.data, error: errorText(error) }));
      }
      if (running && !controller.signal.aborted) timer = setTimeout(read, previewInterval);
    }
    void read();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [endpoint, request, revision, refresh, running, fileStart]);

  const current = preview.data;
  const files = current?.files ?? [];
  const selected = files.find(file => file.key === chosen) ?? files[0];
  const applied = appliedBranch !== undefined || current?.applied;
  const target = branchName(appliedBranch ?? current?.branch ?? "");
  const stale = !!preview.error || !!preview.refreshing;
  const applyPath = endpoint + "/apply-worktree";
  const previous = useSyncExternalStore(subscribeJournal, () =>
    pendingWrites().find(entry => entry.path === applyPath && entry.method === "POST")?.key);
  const outstanding = !!previous && !write.busy && !applied;
  const reconcileNeeded = current?.reconcile_needed && !applied;
  const reconcileRevision = reconcileNeeded && !stale && !context.readOnly && current.revision?.trim() ? current.revision : undefined;
  const patchURL = !applied && !reconcileNeeded && (selected || fileStarts.length > 1) && current?.revision && !stale
    ? query(endpoint + "/worktree/patch", { revision: current.revision })
    : undefined;
  const matches = !!confirming && confirming.revision === current?.revision && confirming.source === current.branch;
  const canApply = !running && !context.readOnly && current?.apply_allowed && !!current.branch?.trim() && !!current.revision?.trim() &&
    !!files.length && !stale && !applied && !reconcileNeeded && !outstanding && !unresolved;
  const active = canApply && matches ? confirming : undefined;
  const mergePath = active?.mode === "three_way"
    ? query(endpoint + "/worktree/three-way", { revision: active.revision }) : undefined;
  const merge = mergePath && mergePreview?.path === mergePath ? mergePreview.data : undefined;
  const mergeError = mergePath && mergePreview?.path === mergePath ? mergePreview.error : undefined;
  const mergeVersion = merge?.state === "ready" && current?.branch && merge.branch &&
    branchName(merge.branch) === branchName(current.branch) && merge.version?.trim() ? merge.version : undefined;
  const conflicts = merge?.state === "conflict" ? merge.paths ?? [] : [];
  const selectedConflict = conflicts.find(file => file.key === chosenConflict) ?? conflicts[0];
  const fields = active && (active.mode !== "three_way" || mergeVersion);
  const missing = fields ? [
    active.mode === "new_branch" && !active.branch.trim() && "新分支名称",
    !active.name.trim() && "提交作者", !active.email.trim() && "作者邮箱", !active.message.trim() && "提交说明",
  ].filter(Boolean) : [];
  const validConfirmation = fields && !missing.length && (active.mode !== "current" || !current?.current_blocked);
  const changed = confirming && current && !matches && !applied && !reconcileNeeded;

  useEffect(() => {
    if (applyError || write.busy || mergeError) {
      const stage = dialog.current?.querySelector(".worktree-review-stage");
      if (stage) stage.scrollTop = 0;
    }
  }, [applyError, write.busy, mergeError]);

  useEffect(() => {
    if (!changed) return;
    setSaved(confirming);
    setConfirming(undefined);
    setMergePreview(undefined);
    setChosenConflict(undefined);
  }, [changed, confirming]);

  useEffect(() => {
    if (!mergePath) return;
    const controller = new AbortController();
    request<WorktreeThreeWayPlan>(mergePath, { signal: controller.signal }).then(
      data => { if (!controller.signal.aborted) setMergePreview({ path: mergePath, data }); },
      cause => { if (!controller.signal.aborted) setMergePreview({ path: mergePath, error: errorText(cause) }); },
    );
    return () => controller.abort();
  }, [mergePath, request]);

  function update(value: Confirmation) {
    if (value.mode !== confirming?.mode) {
      setMergePreview(undefined);
      setChosenConflict(undefined);
      setApplyError(undefined);
    }
    setConfirming(value);
  }

  function begin() {
    if (!current || !canApply || write.busy) return;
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
    setSaved(confirming);
    setConfirming(undefined);
    setMergePreview(undefined);
    setChosenConflict(undefined);
    setApplyError(undefined);
    requestAnimationFrame(() => dialog.current?.querySelector<HTMLButtonElement>(".worktree-begin")?.focus());
  }

  function reload() {
    setPreview(previous => ({ data: previous.data, refreshing: true }));
    setMergePreview(undefined);
    setChosenConflict(undefined);
    setFileStarts([0]);
    setRefresh(value => value + 1);
  }

  function failed(error: unknown, mode: "confirm" | "reconcile") {
    const { status, problem } = failure(error);
    const reason = problem?.message || errorText(error);
    const action = mode === "reconcile" ? "核对原合回" : "合回";
    if (status === 409 || status === 412 || status === 428) {
      setSaved(confirming);
      setConfirming(undefined);
      setApplyError(problem?.message || (mode === "reconcile" ? "合回状态已变化，正在重新读取回执。" : "合回条件已变化。请重新核对当前变更。"));
      reload();
    } else if (!status || status >= 500) {
      setUnresolved(true);
      setConfirming(undefined);
      setApplyError(reason);
      reload();
    } else {
      setApplyError(action + "失败：" + reason);
    }
  }

  async function apply(mode: "confirm" | "reconcile") {
    if (write.busy || context.readOnly) return;
    let body: WorktreeApplyInput;
    if (mode === "reconcile" && reconcileRevision) {
      const original = pendingWrites().find(item => item.path === applyPath && item.method === "POST");
      const input = original?.body as WorktreeApplyInput | undefined;
      if (original && (input?.revision !== reconcileRevision ||
        (input.new_branch && branchName(input.new_branch) !== target))) {
        setApplyError("原请求和当前待核对范围不符，请在「写入待确认」核对原请求。");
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
    const result = await write.send<WorktreeApplyResult>(applyPath, "POST", body, receipt => {
      if (receipt?.applied !== true) throw new ApiError(0, { code: "unavailable", message: "尚无最终合回回执。" });
      return `“${taskTitle}”已合回 ${branchName(receipt.branch || "目标分支")}。`;
    }, error => failed(error, mode));
    if (result?.applied) {
      setAppliedBranch(result.branch || "");
      setConfirming(undefined);
      setSaved(undefined);
      setUnresolved(false);
    }
  }

  return <dialog ref={dialog} className="ui-dialog worktree-review worktree-review-task" aria-labelledby={title} onClose={onClose}
    data-receipt={!!(applied || reconcileNeeded)}
    onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}
    onKeyDown={event => {
      if (event.key !== "Escape") return;
      event.stopPropagation();
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) event.preventDefault();
    }}>
    <div className="worktree-review-layout">
      <header className="ui-dialog-header worktree-review-header">
        <div>
          <div className="worktree-review-title">
            <h2 id={title}>审阅工作树变更</h2>
            <span>{taskTitle}</span>
            {running && !applied && !reconcileNeeded && <span role="status">执行中，预览会更新</span>}
          </div>
          {!applied && (target || reconcileNeeded) && <p>
            {reconcileNeeded ? "待核对目标分支" : "源分支"} <code>{target || "目标分支"}</code>
          </p>}
        </div>
        <button type="button" className="icon-button" aria-label="关闭审阅" data-tip="关闭审阅" onClick={() => dialog.current?.close()}>
          <Icon name="close" size={16} />
        </button>
      </header>
      <div className="worktree-review-body">
        {current && merge && selectedConflict ? <>
          <nav aria-label="冲突文件" className="worktree-review-files">
            <h3>冲突文件</h3>
            <ul>
              {conflicts.map(file => <li key={file.key}>
                <button type="button" aria-pressed={file === selectedConflict} onClick={() => setChosenConflict(file.key)}>
                  <span>{file.path}</span>{" "}
                  <small className="danger">{conflictLabels[file.type] ?? "冲突"}</small>
                </button>
              </li>)}
            </ul>
          </nav>
          <WorktreeFileDiff key={"conflict:" + selectedConflict.key} file={selectedConflict} context={context} conflict
            path={query(endpoint + "/worktree/three-way/diff", { revision: current.revision, version: merge.version, file: selectedConflict.key })} />
        </> : current && !applied && !reconcileNeeded && (files.length > 0 || fileStarts.length > 1) && <>
          <nav aria-label="变更文件" className="worktree-review-files">
            <h3>变更文件</h3>
            {chosen && selected && chosen !== selected.key && <p role="status">已改为显示本页首个文件。</p>}
            <ul>
              {files.map(file => <li key={file.key}>
                <button type="button" aria-pressed={file === selected} onClick={() => setChosen(file.key)}>
                  <span>{file.path}</span>
                  <small data-change={file.type}>{changeLabels[file.type]}</small>
                </button>
              </li>)}
            </ul>
            {(fileStarts.length > 1 || !!current.next_file) && <div className="worktree-review-file-pages button-row">
              {fileStarts.length > 1 && <button type="button" className="button-ghost" onClick={() => showFiles(fileStarts.slice(0, -1))}>上一页文件</button>}
              {current.next_file && !fileStarts.includes(current.next_file) ? <>
                <span className="muted">还有其他变更</span>
                <button type="button" className="button-ghost" onClick={() => {
                  const next = current.next_file;
                  if (next !== undefined) showFiles([...fileStarts, next]);
                }}>下一页文件</button>
              </> : null}
            </div>}
          </nav>
          {selected && <WorktreeFileDiff key={selected.key} file={selected} context={context}
            path={query(endpoint + "/worktree/file", { revision: current.revision, key: selected.key })} />}
        </>}
        {!current && !preview.error && <p className="worktree-review-notice" role="status">正在读取工作树变更…</p>}
        {current && files.length === 0 && !preview.error && !reconcileNeeded && !applied &&
          <p className="worktree-review-notice" role="status">当前页没有文件变更。</p>}
      </div>
      <footer className="worktree-review-footer">
        <div className="worktree-review-stage">
          {preview.refreshing && current && <p role="status">正在更新变更，仍显示上次预览…</p>}
          {preview.error && <p role="alert">{current ? "变更更新失败，仍显示上次预览：" : "读取工作树变更失败："}{preview.error}</p>}
          {preview.error && !current && fileStarts.length > 1 &&
            <button type="button" className="button-link" onClick={() => showFiles(fileStarts.slice(0, -1))}>上一页文件</button>}
          {applied && <p role="status">已合回 {target || "目标分支"}。</p>}
          {!applied && applyError && <p role="alert" data-pending={unresolved}>{applyError}</p>}
          {write.busy && <p role="status">正在等待回执。关闭审阅不会撤销请求，可在执行记录中重新核对。</p>}
          {reconcileNeeded && <p role="status">
            {!applyError && "已确认的合回尚无最终回执。"}{!current.revision?.trim() ? "缺少已确认版本，请重新读取变更。" :
              context.readOnly ? "请在可写状态下核对。" : "核对可能继续写入原目标分支，或创建原定的新分支。"}
          </p>}
          {!applied && !reconcileNeeded && !write.busy && (unresolved || outstanding) && <p role="status">
            合回结果待核对。请重新读取变更，或到「写入待确认」核对原请求。
          </p>}
          {canApply && !active && saved && <p role="status">
            {saved.revision !== current?.revision || saved.source !== current?.branch || applyError ?
              "原确认已失效。填写内容仍保留，请核对最新差异后重新选择合回方式。" : "已返回审阅，填写内容保留到关窗。"}
          </p>}
          {canApply && !active && current?.current_blocked && <p className="worktree-blocked">{current.current_blocked}</p>}
          {active && <WorktreeConfirmation value={active} update={update} blocked={current?.current_blocked}
            busy={write.busy} ready={!!mergeVersion} merge={merge} error={mergeError} />}
          {current && !canApply && !applied && !reconcileNeeded && !outstanding && !unresolved &&
            (current.apply_reason || !!files.length) && !stale &&
            <p>{current.apply_reason || (context.readOnly ? "当前为只读，不能合回。" :
              running ? "执行结束后可确认是否合回。" : "当前变更暂不能合回。")}</p>}
        </div>
        <div className="worktree-review-actions">
          <div className="worktree-read-actions">
            <button type="button" className="button-ghost" onClick={reload} disabled={write.busy || preview.refreshing}
              data-tip={merge ? "从文件首页重读变更并重新预览三方合并" : undefined}>重新读取变更</button>
            {patchURL && <WorktreePatchActions key={patchURL} url={patchURL} />}
          </div>
          {reconcileRevision && <button type="button" className="primary" onClick={() => void apply("reconcile")} disabled={write.busy}>
            {write.busy ? "正在核对…" : "核对并完成原合回"}
          </button>}
          {active ? <div className="worktree-write-actions">
            {missing.length > 0 && <small>请填写{missing.join("、")}</small>}
            <button type="button" className="button-secondary" onClick={back} disabled={write.busy}
              data-tip="退出确认，填写内容保留到关窗">返回审阅</button>
            <button type="button" className="primary" onClick={() => void apply("confirm")} disabled={write.busy || !validConfirmation}>
              {write.busy ? "正在合回…" : "确认合回"}
            </button>
          </div> : canApply && <button type="button" className="primary worktree-begin" disabled={write.busy} onClick={begin}>
            选择合回方式
          </button>}
        </div>
      </footer>
    </div>
  </dialog>;
}
