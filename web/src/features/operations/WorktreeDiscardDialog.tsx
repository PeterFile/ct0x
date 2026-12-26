import { useLayoutEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { openDialogStep } from "../../ui/dialogStep";
import { Icon } from "../../Icon";
import { ApiError, errorText, pendingWrites } from "../../api/client";
import type { Attempt, WorktreeDiscardInput, WorktreeDiscardPreview } from "../../api/types";
import { formatDateTime } from "../../ui/format";
import { failure, useRead, type PanelContext, type Write } from "./shared";
import "./WorktreeDiscardDialog.css";

type Props = {
  endpoint: string; attempt: Attempt; taskTitle: string; identifier: string; trigger: HTMLButtonElement; onReleased: () => void;
  context: PanelContext; write: Write; onClose: () => void;
};

export default function WorktreeDiscardDialog(props: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const title = useId();
  const [read, setRead] = useState(0);
  const close = props.onClose;
  const { write, trigger } = props;

  useLayoutEffect(() => openDialogStep(dialog.current!, trigger), [trigger]);

  return createPortal(<dialog ref={dialog} className="ui-dialog worktree-discard" aria-labelledby={title}
    onClick={event => { if (event.target === event.currentTarget && !write.busy) close(); }}
    onKeyDown={event => {
      if (event.key !== "Escape") return;
      event.stopPropagation();
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || write.busy) event.preventDefault();
    }} onCancel={event => { event.stopPropagation(); event.preventDefault(); if (!write.busy) close(); }}>
    <header className="ui-dialog-header">
      <h2 id={title}>丢弃工作树</h2>
      <button type="button" className="icon-button" disabled={write.busy} aria-label="关闭丢弃确认" onClick={close}>
        <Icon name="close" size={16} />
      </button>
    </header>
    <DiscardConfirmation key={JSON.stringify([read, props.context.revision, props.attempt.updated_at])} {...props} onRead={() => setRead(value => value + 1)} />
  </dialog>, document.body);
}

function DiscardConfirmation({ endpoint, attempt, taskTitle, identifier, onReleased, context, write, onClose, onRead }: Props & { onRead: () => void }) {
  const { data, error } = useRead<WorktreeDiscardPreview>(context, endpoint, true);
  const input = useId();
  const hint = useId();
  const [confirmation, setConfirmation] = useState("");
  const [composing, setComposing] = useState(false);
  const [problem, setProblem] = useState<{ text: string; reread: boolean }>();
  const previous = pendingWrites().filter(item => item.path === endpoint && item.method === "POST");
  const paths = data?.paths ?? [];
  const updated = identifier + " · 更新于 " + formatDateTime(attempt.updated_at);
  const valid = data && data.task_title === taskTitle && data.revision?.trim() && data.confirmation?.trim() &&
    Array.isArray(paths) && Number.isSafeInteger(data.file_count) && data.file_count >= paths.length;
  const mismatch = data && previous.length > 0 && !previous.every(entry => {
    const body = entry.body as WorktreeDiscardInput | undefined;
    return body?.revision === data.revision && body.confirmation === data.confirmation;
  });
  const reread = !!error || !!problem?.reread || (!!data && !valid) || mismatch;
  const confirmed = !!valid && data.confirmation === confirmation && !reread && !composing && !context.readOnly;

  async function discard() {
    if (!data || !confirmed || write.busy) return;
    setProblem(undefined);
    const body: WorktreeDiscardInput = { revision: data.revision, confirmation };
    const result = await write.send<Attempt>(endpoint, "POST", body, receipt => {
      if (receipt?.id !== attempt.id || receipt.project_id !== attempt.project_id || receipt.channel_id !== attempt.channel_id ||
        receipt.task_id !== attempt.task_id || receipt.worktree?.state !== "released") {
        throw new ApiError(0, { code: "unavailable", message: "尚未收到本轮工作树已释放的回执。" });
      }
      return `“${taskTitle}” · ${updated}，本轮工作树已丢弃。`;
    }, cause => {
      const { status, problem: detail } = failure(cause);
      setProblem({ text: detail?.message || errorText(cause), reread: !status || status >= 500 || status === 409 || status === 412 || status === 428 });
    });
    if (result) {
      onReleased();
      onClose();
    }
  }

  return <>
    <div className="ui-dialog-body worktree-discard-body">
      <div className="worktree-discard-target">
        <strong>{taskTitle}</strong>
        <span>{updated}</span>
      </div>
      {context.readOnly && <p role="alert">当前无法确认本轮状态，不能丢弃。请先返回工作树列表核对。</p>}
      {error && <p role="alert">读取丢弃范围失败：{error}</p>}
      {!data && !error && <p role="status">正在读取丢弃范围…</p>}
      {data && <>
        <p className="worktree-discard-warning">将永久删除此轮的整个私有工作树，包括未跟踪和已忽略的内容。</p>
        {data.pending && <p className="worktree-discard-pending" role="status">上次丢弃仍待核对，只能核对并重试原请求。</p>}
        {!valid ? <p role="alert">任务或删除范围不完整，请重新读取范围。</p> :
          mismatch ? <p role="alert">与本浏览器中的原请求不符，请先到「写入待确认」核对。</p> : <>
            {(!data.pending || data.file_count > 0) && <section aria-label="待删除内容">
              <h3>待删除内容 · 共 {data.file_count} 项{paths.length < data.file_count && ` · 仅预览 ${paths.length} 项`}</h3>
              {paths.length > 0 && <ul tabIndex={0} aria-label="路径预览">
                {paths.map(path => <li key={path}><code>{path}</code></li>)}
              </ul>}
            </section>}
            <div className="worktree-discard-confirmation">
              <label htmlFor={input}>确认文字</label>
              <p id={hint} className="worktree-discard-hint">逐字输入 <code>{data.confirmation}</code></p>
              <input id={input} value={confirmation} onChange={event => setConfirmation(event.currentTarget.value)}
                onCompositionStart={() => setComposing(true)} onCompositionEnd={() => setComposing(false)}
                aria-describedby={hint} autoComplete="off" spellCheck={false} disabled={write.busy || reread} />
            </div>
          </>}
      </>}
    </div>
    <footer className="ui-dialog-footer">
      {problem && <p role="alert">
        {problem.text}
        {problem.reread && <span>{problem.text.includes("重新读取范围") ? "重读后需再次输入确认文字。" : "请重新读取范围并再次输入确认文字。"}</span>}
      </p>}
      {write.busy && <p role="status">正在等待丢弃回执，收到回执前不能关闭。</p>}
      <div className="button-row">
        <button type="button" className="button-secondary" onClick={onClose} disabled={write.busy}>取消</button>
        {reread && <button type="button" className="button-link" onClick={onRead} disabled={write.busy}>重新读取范围</button>}
        {data && <button type="button" className="danger-solid" disabled={!confirmed || write.busy}
          onClick={() => void discard()}>确认丢弃本轮工作树</button>}
      </div>
    </footer>
  </>;
}
