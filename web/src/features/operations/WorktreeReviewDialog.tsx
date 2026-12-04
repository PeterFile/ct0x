import { useEffect, useId, useMemo, useRef, useState } from "react";
import { Decoration, Diff, Hunk, parseDiff, type FileData } from "react-diff-view";
import type { WorktreeApplyResult, WorktreePreview } from "../../api/types";
import { errorText, failure, type PanelContext, type Write } from "./shared";
import "react-diff-view/style/index.css";
import "./worktree-review.css";

const changeLabels = { add: "新增", delete: "删除", modify: "修改", rename: "重命名", copy: "复制" };
const previewInterval = 2000;

function fileKey(file: FileData) {
  return JSON.stringify([file.oldPath, file.newPath]);
}

function filePath(file: FileData) {
  return (file.type === "delete" ? file.oldPath : file.newPath).replace(/\t$/, "");
}

function branchName(branch: string) {
  return branch.replace(/^refs\/heads\//, "");
}

function readFiles(patch: string) {
  if (!patch.trim()) return [];
  try {
    const files = parseDiff(patch);
    return files.length ? files : undefined;
  } catch {
    return undefined;
  }
}

type Props = { endpoint: string; running: boolean; context: PanelContext; write: Write; onClose: () => void };
type Preview = { data?: WorktreePreview; error?: string };
type Confirmation = Pick<WorktreePreview, "branch" | "revision">;

export default function WorktreeReviewDialog({ endpoint, running, context, write, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const title = useId();
  const [preview, setPreview] = useState<Preview>({});
  const [refresh, setRefresh] = useState(0);
  const [chosen, setChosen] = useState<string>();
  const [confirming, setConfirming] = useState<Confirmation>();
  const [applyError, setApplyError] = useState<string>();
  const [appliedBranch, setAppliedBranch] = useState<string>();
  const { request, revision } = context;

  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function read() {
      try {
        const data = await request<WorktreePreview>(endpoint + "/worktree", { signal: controller.signal });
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
  }, [endpoint, request, revision, refresh, running]);

  const patch = preview.data?.patch ?? "";
  const files = useMemo(() => readFiles(patch), [patch]);
  const selected = files?.find(file => fileKey(file) === chosen) ?? files?.[0];
  const current = preview.data;
  const applied = appliedBranch !== undefined || current?.applied;
  const reconcileNeeded = current?.reconcile_needed && !applied;
  const reconcileRevision = reconcileNeeded && !preview.error ? current.revision : undefined;
  const matches = !!confirming && confirming.revision === current?.revision && confirming.branch === current.branch;
  const canApply = current?.apply_allowed && !!current.branch && !!current.revision && !!files?.length &&
    !preview.error && !applied && !reconcileNeeded;

  function reload() {
    setPreview({});
    setRefresh(value => value + 1);
  }

  async function apply(mode: "confirm" | "reconcile") {
    const confirmedRevision = canApply && matches ? confirming?.revision : undefined;
    const applyRevision = mode === "reconcile" ? reconcileRevision : confirmedRevision;
    if (!applyRevision || write.busy) return;
    setApplyError(undefined);
    const result = await write.send<WorktreeApplyResult>(endpoint + "/apply-worktree", "POST",
      { revision: applyRevision }, result => result.applied ? "工作树变更已合回。" : "正在等待合回回执。", error => {
        const status = failure(error).status;
        if (status === 409 || status === 412) {
          setConfirming(undefined);
          setApplyError(mode === "reconcile" ? "合回状态已变化，正在重新读取回执。" : "合回条件已变化。请重新核对当前变更。");
          reload();
        } else {
          setApplyError(errorText(error));
        }
      });
    if (result?.applied) {
      setAppliedBranch(result.branch);
      setConfirming(undefined);
    }
  }

  return <dialog ref={dialog} className="worktree-review" aria-labelledby={title} onClose={onClose}>
    <div className="worktree-review-layout">
      <header className="worktree-review-header">
        <div>
          <h2 id={title}>审阅工作树变更</h2>
          {current?.branch && <p>目标分支 <code>{branchName(current.branch)}</code></p>}
        </div>
        <button type="button" onClick={() => dialog.current?.close()}>关闭审阅</button>
      </header>
      <div className="worktree-review-body">
        {selected && files && <>
          <nav aria-label="变更文件" className="worktree-review-files">
            <ul>
              {files.map(file => <li key={fileKey(file)}>
                <button type="button" aria-pressed={file === selected} onClick={() => setChosen(fileKey(file))}>
                  <span>{filePath(file)}</span>
                  <small>{changeLabels[file.type]}</small>
                </button>
              </li>)}
            </ul>
          </nav>
          <div className="worktree-review-diff" role="region" aria-label="文件差异" tabIndex={0}>
            <h3>{filePath(selected)}</h3>
            {(selected.type === "rename" || selected.type === "copy") && <p>原文件 <code>{selected.oldPath.replace(/\t$/, "")}</code></p>}
            {selected.hunks.length ? <Diff viewType="unified" diffType={selected.type} hunks={selected.hunks}>
              {hunks => hunks.flatMap(hunk => [
                <Decoration key={`range:${hunk.content}`} contentClassName="worktree-review-range">
                  <span>原行 {hunk.oldStart || "—"} · 新行 {hunk.newStart || "—"}</span>
                </Decoration>,
                <Hunk key={hunk.content} hunk={hunk} />,
              ])}
            </Diff> : <p className="muted">此文件没有可显示的文本差异。</p>}
          </div>
        </>}
        {!current && !preview.error && <p className="worktree-review-notice" role="status">正在读取工作树变更…</p>}
        {current && files?.length === 0 && !preview.error && !reconcileNeeded &&
          <p className="worktree-review-notice">当前没有文件变更。</p>}
        {files === undefined && <p className="worktree-review-notice" role="alert">无法显示此差异，请重新读取。</p>}
      </div>
      <footer className="worktree-review-footer">
        {preview.error && <p role="alert">{preview.error}</p>}
        {applyError && <p role="alert">{applyError}</p>}
        {current && confirming && !matches && !applyError && !reconcileNeeded &&
          <p role="status">变更已更新。请核对当前差异后重新确认。</p>}
        {applied && <p role="status">已合回 {branchName(appliedBranch ?? current?.branch ?? "目标分支")}。</p>}
        {reconcileNeeded && <p role="status">已确认的合回尚无最终回执。对账会核实合回结果。</p>}
        {canApply && confirming && matches && <p>将当前审阅版本合回 <code>{branchName(confirming.branch)}</code>。</p>}
        {current && !canApply && !applied && !reconcileNeeded && (current.apply_reason || !!files?.length) && !preview.error &&
          <p>{current.apply_reason || (running ? "执行结束后可确认是否合回。" : "当前变更暂不能合回。")}</p>}
        <div className="button-row">
          <button type="button" onClick={reload} disabled={write.busy}>重新读取变更</button>
          {reconcileRevision && <button type="button" className="primary" onClick={() => void apply("reconcile")} disabled={write.busy}>
            {write.busy ? "正在对账…" : "对账合回"}
          </button>}
          {canApply && confirming && matches ? <>
            <button type="button" onClick={() => setConfirming(undefined)} disabled={write.busy}>返回审阅</button>
            <button type="button" className="primary" onClick={() => void apply("confirm")} disabled={write.busy}>
              {write.busy ? "正在合回…" : "确认合回"}
            </button>
          </> : canApply && current && <button type="button" className="primary" disabled={write.busy} onClick={() => {
            setApplyError(undefined);
            setConfirming({ branch: current.branch, revision: current.revision });
          }}>合回分支</button>}
        </div>
      </footer>
    </div>
  </dialog>;
}
