import { useEffect, useId, useMemo, useRef, useState } from "react";
import { Decoration, Diff, Hunk, parseDiff, type FileData } from "react-diff-view";
import { query } from "../../api/client";
import type { WorktreeApplyInput, WorktreeApplyResult, WorktreeDiffFile, WorktreeDiffPage, WorktreePreview } from "../../api/types";
import { errorText, failure, useRead, type PanelContext, type Write } from "./shared";
import "react-diff-view/style/index.css";
import "./worktree-review.css";

const changeLabels = { add: "新增", delete: "删除", modify: "修改", rename: "重命名", copy: "复制" };
const previewInterval = 2000;

function branchName(branch: string) {
  return branch.replace(/^refs\/heads\//, "");
}

function readDiff(patch: string): FileData | undefined {
  try {
    return parseDiff(patch)[0];
  } catch {
    return undefined;
  }
}

function FileDiff({ endpoint, revision, file, context }: {
  endpoint: string; revision: string; file: WorktreeDiffFile; context: PanelContext;
}) {
  const [cursors, setCursors] = useState([""]);
  const cursor = cursors.at(-1);
  const { data, error } = useRead<WorktreeDiffPage>({ ...context, revision: 0 }, query(endpoint, { revision, key: file.key, cursor }));
  const parsed = useMemo(() => data && !data.partial ? readDiff(data.patch) : undefined, [data]);

  return <div className="worktree-review-diff" role="region" aria-label="文件差异" tabIndex={0}>
    <h3>{file.path}</h3>
    {file.old_path && <p>原文件 <code>{file.old_path}</code></p>}
    {error && <p role="alert">{error}</p>}
    {!data && !error && <p role="status">正在读取文件差异…</p>}
    {data && (data.partial || !parsed) && <pre className="worktree-review-patch">{data.patch}</pre>}
    {parsed && (parsed.hunks.length ? <Diff viewType="unified" diffType={parsed.type} hunks={parsed.hunks}>
      {hunks => hunks.flatMap(hunk => [
        <Decoration key={`range:${hunk.content}`} contentClassName="worktree-review-range">
          <span>原行 {hunk.oldStart || "—"} · 新行 {hunk.newStart || "—"}</span>
        </Decoration>,
        <Hunk key={hunk.content} hunk={hunk} />,
      ])}
    </Diff> : <p className="muted">此文件没有可显示的文本差异。</p>)}
    {(cursors.length > 1 || data?.next_cursor) && <div className="worktree-review-pages button-row">
      {cursors.length > 1 && <button type="button" onClick={() => setCursors(previous => previous.slice(0, -1))}>上一段差异</button>}
      {data?.next_cursor ? <button type="button" onClick={() => {
        const next = data.next_cursor;
        if (next !== undefined) setCursors(previous => [...previous, next]);
      }}>下一段差异</button> : null}
    </div>}
  </div>;
}

type Props = { endpoint: string; running: boolean; expectedRevision?: string; context: PanelContext; write: Write; onClose: () => void };
type Preview = { data?: WorktreePreview; error?: string };
type Confirmation = {
  source: string;
  revision: string;
  mode: NonNullable<WorktreeApplyInput["mode"]>;
  branch: string;
  message: string;
  name: string;
  email: string;
};

export default function WorktreeReviewDialog({ endpoint, running, expectedRevision, context, write, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const copyRequest = useRef<AbortController>(undefined);
  const title = useId();
  const [preview, setPreview] = useState<Preview>({});
  const [refresh, setRefresh] = useState(0);
  const [chosen, setChosen] = useState<string>();
  const [fileStarts, setFileStarts] = useState([0]);
  const [copyState, setCopyState] = useState("");
  const [copying, setCopying] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation>();
  const [applyError, setApplyError] = useState<string>();
  const [appliedBranch, setAppliedBranch] = useState<string>();
  const { request, revision } = context;
  const fileStart = fileStarts.at(-1) ?? 0;

  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function read() {
      try {
        const data = await request<WorktreePreview>(query(endpoint + "/worktree", { start: fileStart || undefined, revision: expectedRevision }), { signal: controller.signal });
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
  }, [endpoint, request, revision, refresh, running, fileStart, expectedRevision]);

  const current = preview.data;
  const files = current?.files ?? [];
  const selected = files.find(file => file.key === chosen) ?? files[0];
  const applied = appliedBranch !== undefined || current?.applied;
  const patchURL = !applied && (selected || fileStarts.length > 1) && current?.revision && !preview.error
    ? query(endpoint + "/worktree/patch", { revision: current.revision })
    : undefined;
  useEffect(() => () => copyRequest.current?.abort(), [patchURL]);

  const reconcileNeeded = current?.reconcile_needed && !applied;
  const reconcileRevision = reconcileNeeded && !preview.error ? current.revision : undefined;
  const matches = !!confirming && confirming.revision === current?.revision && confirming.source === current.branch;
  const validConfirmation = confirming && confirming.message.trim() && confirming.name.trim() && confirming.email.trim() &&
    (confirming.mode === "new_branch" ? confirming.branch.trim() : !current?.current_blocked);
  const canApply = current?.apply_allowed && !!current.branch && !!current.revision && !!files.length &&
    !preview.error && !applied && !reconcileNeeded;

  function reload() {
    setPreview({});
    setCopyState("");
    setFileStarts([0]);
    setRefresh(value => value + 1);
  }

  async function copyPatch() {
    if (!patchURL || copying) return;
    const controller = new AbortController();
    copyRequest.current = controller;
    setCopying(true);
    setCopyState("");
    try {
      const response = await fetch(patchURL, { mode: "same-origin", redirect: "error", signal: controller.signal });
      if (!response.ok) throw new Error();
      const bytes = await response.arrayBuffer();
      let patch: string;
      try {
        patch = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
      } catch {
        setCopyState("补丁含非 UTF-8 内容，请导出原文件。");
        return;
      }
      if (controller.signal.aborted || !dialog.current?.open) return;
      await navigator.clipboard.writeText(patch);
      setCopyState("补丁已复制。");
    } catch {
      if (!controller.signal.aborted) setCopyState("无法复制补丁，请重试或导出文件。");
    } finally {
      if (copyRequest.current === controller) {
        copyRequest.current = undefined;
        setCopying(false);
      }
    }
  }

  async function apply(mode: "confirm" | "reconcile") {
    let body: WorktreeApplyInput;
    if (mode === "reconcile" && reconcileRevision) {
      body = { revision: reconcileRevision };
    } else if (mode === "confirm" && canApply && matches && confirming && validConfirmation) {
      body = {
        revision: confirming.revision, mode: confirming.mode,
        new_branch: confirming.mode === "new_branch" ? confirming.branch.trim() : undefined,
        message: confirming.message.trim(),
        author: { name: confirming.name.trim(), email: confirming.email.trim() },
      };
    } else {
      return;
    }
    if (write.busy) return;
    setApplyError(undefined);
    const result = await write.send<WorktreeApplyResult>(endpoint + "/apply-worktree", "POST",
      body, result => result.applied ? "工作树变更已合回。" : "正在等待合回回执。", error => {
        const { status, problem } = failure(error);
        if (status === 409 || status === 412) {
          setConfirming(undefined);
          setApplyError(problem?.message || (mode === "reconcile" ? "合回状态已变化，正在重新读取回执。" : "合回条件已变化。请重新核对当前变更。"));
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
          {current?.branch && <p>{applied ? "合入分支" : "源分支"} <code>{branchName(appliedBranch ?? current.branch)}</code></p>}
        </div>
        <button type="button" onClick={() => dialog.current?.close()}>关闭审阅</button>
      </header>
      <div className="worktree-review-body">
        {current && !applied && !reconcileNeeded && (files.length > 0 || fileStarts.length > 1) && <>
          <nav aria-label="变更文件" className="worktree-review-files">
            <ul>
              {files.map(file => <li key={file.key}>
                <button type="button" aria-pressed={file === selected} onClick={() => setChosen(file.key)}>
                  <span>{file.path}</span>
                  <small>{changeLabels[file.type]}</small>
                </button>
              </li>)}
            </ul>
            {fileStarts.length > 1 && <button type="button" onClick={() => {
              setPreview({});
              setFileStarts(previous => previous.slice(0, -1));
            }}>上一页文件</button>}
            {current.next_file ? <button type="button" onClick={() => {
              const next = current.next_file;
              setPreview({});
              if (next !== undefined) setFileStarts(previous => [...previous, next]);
            }}>下一页文件</button> : null}
          </nav>
          {selected && <FileDiff key={`${current.revision}:${selected.key}`} endpoint={endpoint + "/worktree/file"}
            revision={current.revision} file={selected} context={context} />}
        </>}
        {!current && !preview.error && <p className="worktree-review-notice" role="status">正在读取工作树变更…</p>}
        {current && files.length === 0 && !preview.error && !reconcileNeeded && !applied &&
          <p className="worktree-review-notice">当前页没有文件变更。</p>}
      </div>
      <footer className="worktree-review-footer">
        {preview.error && <p role="alert">{preview.error}</p>}
        {applyError && <p role="alert">{applyError}</p>}
        {copyState && <p role="status">{copyState}</p>}
        {current && confirming && !matches && !applyError && !reconcileNeeded &&
          <p role="status">变更已更新。请核对当前差异后重新确认。</p>}
        {applied && <p role="status">已合回 {branchName(appliedBranch ?? current?.branch ?? "目标分支")}。</p>}
        {reconcileNeeded && <p role="status">已确认的合回尚无最终回执。对账会核实合回结果。</p>}
        {canApply && current?.current_blocked && <p role="status">{current.current_blocked}</p>}
        {canApply && confirming && matches && <div className="worktree-confirmation">
          <label>合入方式
            <select value={confirming.mode} onChange={event => setConfirming({ ...confirming, mode: event.currentTarget.value === "new_branch" ? "new_branch" : "current" })}>
              <option value="current" disabled={!!current?.current_blocked}>合入当前分支</option>
              <option value="new_branch">合入新分支{current?.current_blocked ? "（推荐）" : ""}</option>
            </select>
          </label>
          {confirming.mode === "new_branch" ? <label>新分支名称<input value={confirming.branch}
            onChange={event => setConfirming({ ...confirming, branch: event.currentTarget.value })} /></label>
            : <p>将当前审阅版本合回 <code>{branchName(confirming.source)}</code>。</p>}
          {confirming.mode === "new_branch" && <p className="worktree-commit-message">新分支从审阅基线创建，源工作区保持原状。</p>}
          <label>提交作者<input value={confirming.name} onChange={event => setConfirming({ ...confirming, name: event.currentTarget.value })} /></label>
          <label>作者邮箱<input type="email" value={confirming.email} onChange={event => setConfirming({ ...confirming, email: event.currentTarget.value })} /></label>
          <label className="worktree-commit-message">提交说明<textarea rows={2} value={confirming.message}
            onChange={event => setConfirming({ ...confirming, message: event.currentTarget.value })} /></label>
        </div>}
        {current && !canApply && !applied && !reconcileNeeded && (current.apply_reason || !!files.length) && !preview.error &&
          <p>{current.apply_reason || (running ? "执行结束后可确认是否合回。" : "当前变更暂不能合回。")}</p>}
        <div className="button-row">
          <button type="button" onClick={reload} disabled={write.busy}>重新读取变更</button>
          {patchURL && !applied && <>
            <a className="worktree-patch-download" href={patchURL} download="worktree.patch">导出 .patch</a>
            <button type="button" onClick={() => void copyPatch()} disabled={copying}>{copying ? "正在复制…" : "复制补丁"}</button>
          </>}
          {reconcileRevision && <button type="button" className="primary" onClick={() => void apply("reconcile")} disabled={write.busy}>
            {write.busy ? "正在对账…" : "对账合回"}
          </button>}
          {canApply && confirming && matches ? <>
            <button type="button" onClick={() => setConfirming(undefined)} disabled={write.busy}>返回审阅</button>
            <button type="button" className="primary" onClick={() => void apply("confirm")} disabled={write.busy || !validConfirmation}>
              {write.busy ? "正在合回…" : "确认合回"}
            </button>
          </> : canApply && current && <button type="button" className="primary" disabled={write.busy} onClick={() => {
            setApplyError(undefined);
            setConfirming({
              source: current.branch, revision: current.revision,
              mode: current.current_blocked ? "new_branch" : "current", branch: current.suggested_branch ?? "",
              message: current.commit_message ?? "", name: current.commit_author?.name ?? "", email: current.commit_author?.email ?? "",
            });
          }}>合回分支</button>}
        </div>
      </footer>
    </div>
  </dialog>;
}
