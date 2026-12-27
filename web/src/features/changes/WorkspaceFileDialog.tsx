import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import type { ChangeFilePage, WorkspaceFileChange, WorkspaceFileContent } from "../../api/types";
import { Icon } from "../../Icon";
import { openDialogStep } from "../../ui/dialogStep";
import { id, query, type ApiRequest } from "../operations/shared";
import { splitFilePath } from "./DiffStat";
import { Patch } from "./Patch";
import "../operations/worktree-review.css";

export function WorkspaceFileDialog({
  projectId,
  file,
  request,
  trigger,
  onClose,
}: {
  projectId: string;
  file: WorkspaceFileChange;
  request: ApiRequest;
  trigger?: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ data?: WorkspaceFileContent; error?: string; loading: boolean }>({ loading: true });
  const [tab, setTab] = useState<"content" | "diff">("content");
  const { dir, name } = splitFilePath(file.path);
  const repo = file.repository_name || file.repository_id;
  const repository = repo ? repo + " · " : "";
  const worktree = file.source === "worktree" || Boolean(file.tree_id || repo);

  useEffect(() => openDialogStep(dialog.current!, trigger?.current ?? null), [trigger]);

  useEffect(() => {
    const controller = new AbortController();
    setResult({ loading: true });
    async function read(): Promise<WorkspaceFileContent> {
      if (!worktree) {
        const endpoint = query(`/api/v1/projects/${id(projectId)}/workspace-changes/file`, { path: file.path, run_id: file.run_id });
        return request<WorkspaceFileContent>(endpoint, { signal: controller.signal });
      }
      if (!file.run_id || !file.key || !file.tree_id) throw new Error("工作树文件标识缺失");
      const endpoint = query(`/api/v1/projects/${id(projectId)}/changes/${id(file.run_id)}/file`, { key: file.key, content: "1" });
      const page = await request<ChangeFilePage>(endpoint, { signal: controller.signal });
      const row = page.file;
      if (!row || row.key !== file.key || row.path !== file.path || row.run_id !== file.run_id ||
          row.tree_id !== file.tree_id || row.repository_id !== file.repository_id) {
        throw new Error("工作树文件与所选变更不一致");
      }
      return {
        path: row.path,
        content: page.content,
        patch: page.patch,
        partial: page.partial,
        binary: row.binary,
        deleted: row.action === "deleted",
        truncated: page.truncated,
      };
    }
    read().then(
      data => {
        if (controller.signal.aborted) return;
        setResult({ data, loading: false });
        if ((data.deleted || data.content === undefined) && data.patch) {
          setTab("diff");
        } else {
          setTab("content");
        }
      },
      cause => {
        if (controller.signal.aborted) return;
        const message = typeof cause === "object" && cause !== null && "problem" in cause
          ? (cause as { problem?: { message?: string } }).problem?.message || "无法读取文件内容。"
          : "无法读取文件内容。";
        setResult({ error: message, loading: false });
      },
    );
    return () => controller.abort();
  }, [projectId, file, worktree, request, attempt]);

  const lines = useMemo(() => {
    if (!result.data?.content) return [];
    const normalized = result.data.content.replace(/\r\n?/g, "\n");
    return normalized.endsWith("\n") ? normalized.slice(0, -1).split("\n") : normalized.split("\n");
  }, [result.data?.content]);

  const hasContent = Boolean(result.data && !result.data.deleted && !result.data.binary && result.data.content !== undefined);
  const hasDiff = Boolean(result.data?.patch);
  const unavailable = worktree && result.data && !result.data.binary && !result.data.deleted && !hasContent;

  return createPortal(
    <dialog
      ref={dialog}
      className="ui-dialog workspace-file-dialog"
      aria-label={`查看文件 ${repository}${file.path}`}
      onClose={onClose}
      onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}
    >
      <div className="workspace-file-layout">
        <header className="ui-dialog-header workspace-file-header">
          <div className="workspace-file-title">
            <Icon name="fileCode" size={16} />
            <h2 title={repository + file.path}>
              {(repository || dir) && <span className="workspace-file-dir">{repository}{dir}</span>}
              <span>{name}</span>
            </h2>
          </div>
          {hasContent && hasDiff && <div className="workspace-file-tabs" role="group" aria-label="视图切换">
            <button type="button" className="button-ghost" aria-pressed={tab === "content"} onClick={() => setTab("content")}>
              文件内容
            </button>
            <button type="button" className="button-ghost" aria-pressed={tab === "diff"} onClick={() => setTab("diff")}>
              完整差异
            </button>
          </div>}
          <button type="button" className="icon-button" aria-label="关闭文件" onClick={() => dialog.current?.close()}>
            <Icon name="close" size={16} />
          </button>
        </header>
        <div className="workspace-file-body" tabIndex={0}>
          {result.loading && <p className="workspace-file-state" role="status">正在读取文件…</p>}
          {result.error && <div className="workspace-file-state" role="alert">
            <span>{result.error}</span>
            <button type="button" className="button-link" onClick={() => setAttempt(n => n + 1)}>重试</button>
          </div>}
          {!result.loading && !result.error && result.data && <>
            {unavailable && <p className="workspace-file-notice" role="status">
              {hasDiff ? "无法核对工作副本，仅显示已保存的差异。" : "无法核对工作副本，也没有已保存的差异。"}
            </p>}
            {result.data.binary ? <p className="workspace-file-state">二进制文件，无法显示文本内容。</p> :
              tab === "diff" && hasDiff ? <div className="worktree-review-diff workspace-file-diff">
                <Patch data={{ patch: result.data.patch!, partial: result.data.partial }} />
              </div> :
              unavailable ? null :
              result.data.deleted ? <p className="workspace-file-state">该文件已从工作区删除。</p> :
              <div className="workspace-file-code">
                {result.data.truncated && <p className="workspace-file-notice">文件较大，仅展示前段内容。</p>}
                {lines.length === 0 ? <p className="workspace-file-state">空文件</p> :
                  <table className="workspace-file-table">
                    <tbody>
                      {lines.map((line, index) => <tr key={index}>
                        <td className="workspace-file-ln" aria-hidden="true">{index + 1}</td>
                        <td className="workspace-file-text">{line || " "}</td>
                      </tr>)}
                    </tbody>
                  </table>}
              </div>}
          </>}
        </div>
      </div>
    </dialog>,
    document.body,
  );
}
