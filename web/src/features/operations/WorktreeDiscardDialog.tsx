import { errorMessage } from "../../i18n/remote";
import { t } from "../../i18n/tasks";
import { useId, useState } from "react";
import { createPortal } from "react-dom";
import { Button } from "../../ui/Button";
import { DialogSurface, useDialogExit } from "../../ui/Dialog";
import { Input } from "../../ui/Input";
import { Icon } from "../../Icon";
import { errorText, pendingWrites } from "../../api/client";
import type { Attempt, WorktreeDiscardInput, WorktreeDiscardPreview } from "../../api/types";
import { formatDateTime } from "../../ui/format";
import { failure, useRead, type PanelContext, type Write } from "./shared";
import "./WorktreeDiscardDialog.css";

type Props = {
  endpoint: string; attempt: Attempt; taskTitle: string; identifier: string; trigger: HTMLButtonElement;
  onDiscard: (body: WorktreeDiscardInput, onError: (error: unknown) => void) => Promise<void>;
  context: PanelContext; write: Write; onClose: () => void;
};

export default function WorktreeDiscardDialog(props: Props) {
  const dialog = useDialogExit(props.onClose);
  const title = useId();
  const [read, setRead] = useState(0);
  const { write, trigger } = props;

  return createPortal(<DialogSurface {...dialog} className="ui-dialog worktree-discard" aria-labelledby={title}
    trigger={trigger} busy={write.busy}>
    <header className="ui-dialog-header">
      <h2 id={title}>{t("丢弃工作树")}</h2>
      <Button type="button" variant="icon" disabled={write.busy} aria-label={t("关闭丢弃确认")} onClick={dialog.onDismiss}>
        <Icon name="close" size={16} />
      </Button>
    </header>
    <DiscardConfirmation key={JSON.stringify([read, props.context.revision, props.attempt.updated_at])} {...props}
      onClose={dialog.onDismiss} onRead={() => setRead(value => value + 1)} />
  </DialogSurface>, document.body);
}

function DiscardConfirmation({ endpoint, attempt, taskTitle, identifier, onDiscard, context, write, onClose, onRead }: Props & { onRead: () => void }) {
  const { data, error } = useRead<WorktreeDiscardPreview>(context, endpoint, true);
  const input = useId();
  const hint = useId();
  const [confirmation, setConfirmation] = useState("");
  const [composing, setComposing] = useState(false);
  const [problem, setProblem] = useState<{ text: string; reread: boolean }>();
  const previous = pendingWrites().filter(item => item.path === endpoint && item.method === "POST");
  const paths = data?.paths ?? [];
  const updated = t("{0} · 更新于 {1}", identifier, formatDateTime(attempt.updated_at));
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
    await onDiscard(body, cause => {
      const { status, problem: detail } = failure(cause);
      setProblem({ text: detail?.message || errorText(cause), reread: !status || status >= 500 || status === 409 || status === 412 || status === 428 });
    });
  }

  return <>
    <div className="ui-dialog-body worktree-discard-body">
      <div className="worktree-discard-target">
        <strong>{taskTitle}</strong>
        <span>{updated}</span>
      </div>
      {context.readOnly && <p role="alert">{t("当前无法确认本轮状态，不能丢弃。请先返回工作树列表核对。")}</p>}
      {error && <p role="alert">{t("读取丢弃范围失败：{0}", error)}</p>}
      {!data && !error && <p role="status">{t("正在读取丢弃范围…")}</p>}
      {data && <>
        <p className="worktree-discard-warning">{t("将永久删除此轮的整个私有工作树，包括未跟踪和已忽略的内容。")}</p>
        {data.pending && <p className="worktree-discard-pending" role="status">{t("上次丢弃仍待核对，只能核对并重试原请求。")}</p>}
        {!valid ? <p role="alert">{t("任务或删除范围不完整，请重新读取范围。")}</p> :
          mismatch ? <p role="alert">{t("与本浏览器中的原请求不符，请先到「写入待确认」核对。")}</p> : <>
            {(!data.pending || data.file_count > 0) && <section aria-label={t("待删除内容")}>
              <h3>{t("待删除内容 · 共 {0} 项", data.file_count)}{paths.length < data.file_count && t(" · 仅预览 {0} 项", paths.length)}</h3>
              {paths.length > 0 && <ul tabIndex={0} aria-label={t("路径预览")}>
                {paths.map(path => <li key={path}><code>{path}</code></li>)}
              </ul>}
            </section>}
            <div className="worktree-discard-confirmation">
              <label htmlFor={input}>{t("确认文字")}</label>
              <p id={hint} className="worktree-discard-hint">{t("逐字输入")} <code>{data.confirmation}</code></p>
              <Input id={input} value={confirmation} onChange={event => setConfirmation(event.currentTarget.value)}
                onCompositionStart={() => setComposing(true)} onCompositionEnd={() => setComposing(false)}
                aria-describedby={hint} autoComplete="off" spellCheck={false} disabled={write.busy || reread} />
            </div>
          </>}
      </>}
    </div>
    <footer className="ui-dialog-footer">
      {problem && <p role="alert">
        {errorMessage(problem.text)}
        {problem.reread && <span>{problem.text.includes("重新读取范围") ? t("重读后需再次输入确认文字。") : t("请重新读取范围并再次输入确认文字。")}</span>}
      </p>}
      {write.busy && <p role="status">{t("正在等待丢弃回执，收到回执前不能关闭。")}</p>}
      <div className="button-row">
        <Button type="button" variant="secondary" className="worktree-discard-cancel" onClick={onClose} disabled={write.busy}>{t("取消")}</Button>
        {reread && <Button type="button" variant="link" onClick={onRead} disabled={write.busy}>{t("重新读取范围")}</Button>}
        {data && <Button type="button" variant="destructive" disabled={!confirmed || write.busy}
          onClick={() => void discard()}>{t("确认丢弃本轮工作树")}</Button>}
      </div>
    </footer>
  </>;
}
