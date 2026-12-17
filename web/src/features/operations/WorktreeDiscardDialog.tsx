import { useEffect, useId, useRef, useState } from "react";
import { Icon } from "../../Icon";
import type { Attempt, WorktreeDiscardInput, WorktreeDiscardPreview } from "../../api/types";
import { errorText, failure, Form, useRead, type PanelContext, type Write } from "./shared";
import "./WorktreeDiscardDialog.css";

type Props = { endpoint: string; context: PanelContext; write: Write; onClose: () => void };

export default function WorktreeDiscardDialog({ endpoint, context, write, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const title = useId();
  const [read, setRead] = useState(0);
  const close = () => dialog.current?.close();

  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);

  return <dialog ref={dialog} className="ui-dialog worktree-discard" aria-labelledby={title} onClose={onClose}
    onClick={event => { if (event.target === event.currentTarget && !write.busy) close(); }}
    onKeyDown={event => { if (event.key === "Escape") event.stopPropagation(); }}
    onCancel={event => { if (write.busy) event.preventDefault(); }}>
    <header className="ui-dialog-header">
      <h2 id={title}><Icon name="trash" size={18} /> 丢弃工作树</h2>
      <button type="button" className="icon-button" disabled={write.busy} aria-label="关闭丢弃确认" onClick={close}>
        <Icon name="close" size={16} />
      </button>
    </header>
    <DiscardConfirmation key={read} endpoint={endpoint} context={context} write={write} onClose={close}
      onRead={() => setRead(value => value + 1)} />
  </dialog>;
}

function DiscardConfirmation({ endpoint, context, write, onClose, onRead }: Props & { onRead: () => void }) {
  const { data, error } = useRead<WorktreeDiscardPreview>({ ...context, revision: 0 }, endpoint);
  const input = useId();
  const hint = useId();
  const [confirmation, setConfirmation] = useState("");
  const [problem, setProblem] = useState<{ text: string; reread: boolean }>();
  const paths = data?.paths ?? [];
  const confirmed = !!data?.revision && !!data.confirmation && data.confirmation === confirmation && !problem?.reread;

  async function discard() {
    if (!data || !confirmed || write.busy) return;
    setProblem(undefined);
    const body: WorktreeDiscardInput = { revision: data.revision, confirmation };
    const result = await write.send<Attempt>(endpoint, "POST", body,
      receipt => receipt.worktree?.state === "released" ? "工作树已丢弃。" : "尚未收到工作树丢弃完成的回执。", cause => {
        const { status, problem: detail } = failure(cause);
        const reread = status === 409 || status === 412 || status === 428;
        setProblem({ text: detail?.message || errorText(cause), reread });
      });
    if (result?.worktree?.state === "released") onClose();
    else if (result) setProblem({ text: "尚未收到工作树丢弃完成的回执。", reread: true });
  }

  return <Form onSubmit={discard}>
    <div className="ui-dialog-body worktree-discard-body">
      {error && <p className="ui-callout" data-tone="danger" role="alert">{error}</p>}
      {!data && !error && <p role="status">正在读取丢弃范围…</p>}
      {data && <>
        <p className="worktree-discard-target">{data.task_title}</p>
        <p className="ui-callout" data-tone="danger">将永久删除此轮的整个私有工作树，包括未跟踪和已忽略的内容。</p>
        {data.pending && <p className="ui-callout" data-tone="warning" role="status">上次丢弃仍待核对。请确认后重试原请求。</p>}
        {(!data.pending || data.file_count > 0 || paths.length > 0) && <section aria-label="待删除内容">
          <h3>待删除内容</h3>
          <p>共 {data.file_count} 项。{paths.length < data.file_count && <>此处预览 {paths.length} 项。</>}</p>
          {paths.length > 0 && <ul tabIndex={0} aria-label="路径预览">
            {paths.map(path => <li key={path}><code>{path}</code></li>)}
          </ul>}
        </section>}
        <div className="worktree-discard-confirmation">
          <label htmlFor={input}>确认文字</label>
          <p id={hint} className="worktree-discard-hint">输入 <code>{data.confirmation}</code> 以继续。</p>
          <input id={input} value={confirmation} onChange={event => setConfirmation(event.currentTarget.value)}
            aria-describedby={hint} autoComplete="off" spellCheck={false} disabled={write.busy || problem?.reread} />
        </div>
      </>}
      {problem && <p className="ui-callout" data-tone="danger" role="alert">{problem.text}</p>}
      {write.busy && <p role="status">正在等待丢弃回执…</p>}
    </div>
    <footer className="ui-dialog-footer">
      <button type="button" className="button-secondary" onClick={onClose} disabled={write.busy}>取消</button>
      {(error || problem?.reread) && <button type="button" className="button-secondary" onClick={onRead} disabled={write.busy}>重新读取范围</button>}
      {data && <button type="submit" className="danger-solid" disabled={!confirmed || write.busy}>确认丢弃</button>}
    </footer>
  </Form>;
}
