import { t } from "../../i18n/tasks";
import { useId, useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { pendingWrites, subscribeJournal } from "../../api/client";
import type { Task } from "../../api/types";
import { DialogSurface } from "../../ui/Dialog";
import { Textarea } from "../../ui/Textarea";
import type { PanelContext, Write } from "./shared";
import { Button } from "../../ui/Button";
import { taskStates } from "./task-status";

type Props = {
  open: boolean;
  task: Task;
  path: string;
  write: Write;
  refreshing: boolean;
  feedbackSlot?: PanelContext["feedbackSlot"];
  returnFocusRef?: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
};

export function StopTaskDialog({ open, task, path, write, refreshing, feedbackSlot, returnFocusRef, onClose }: Props) {
  const [reason, setReason] = useState("");
  const [exiting, setExiting] = useState(false);
  const cancelButton = useRef<HTMLButtonElement>(null);
  const slotRef = useRef<HTMLDivElement>(null);
  const summaryId = useId();
  const composing = useRef(false);
  const closed = useRef(true);
  const endpoint = path + "/cancel";
  const pending = () => pendingWrites().some(entry => entry.path === endpoint && entry.method === "POST");
  const unknown = useSyncExternalStore(subscribeJournal, pending);
  const showFeedback = open && write.path === endpoint && !!write.feedback;

  useLayoutEffect(() => {
    closed.current = !open;
    composing.current = false;
  }, [open]);

  useLayoutEffect(() => {
    if (!feedbackSlot || !showFeedback) return;
    const node = slotRef.current;
    if (!node) return;
    feedbackSlot(node);
    return () => feedbackSlot(null);
  }, [feedbackSlot, showFeedback]);

  function close(succeeded = false) {
    if (closed.current) return;
    closed.current = true;
    if (!succeeded && write.path === endpoint && !write.busy && !write.confirmed) {
      write.dismiss();
    }
    setExiting(true);
    onClose();
  }

  async function confirm() {
    if (closed.current || write.busy || refreshing || composing.current || pending()) return;
    const message = reason.trim();
    const receipt = await write.send<Task>(endpoint, "POST", message ? { reason: message } : {},
      result => t("任务状态：{0}。执行资源以各轮终态回执为准。", taskStates[result.status]));
    if (receipt) {
      setReason("");
      close(true);
    }
  }

  if (!open && !exiting) return null;

  return createPortal(
    <DialogSurface
      open={open}
      trigger={returnFocusRef?.current}
      initialFocus={cancelButton}
      busy={write.busy}
      className="ui-dialog task-stop-dialog"
      aria-label={t("停止任务")}
      aria-describedby={summaryId}
      onDismiss={close}
      onClose={() => { if (open) close(); }}
      onExitComplete={() => setExiting(false)}
      onKeyDown={event => {
        if (event.key !== "Escape") return;
        event.preventDefault();
        close();
      }}
    >
      <header className="ui-dialog-header">
        <h3>{t("停止任务")}</h3>
        <Button type="button" variant="icon" aria-label={t("关闭停止任务")} disabled={write.busy} onClick={() => close()}>
          <Icon name="close" size={16} />
        </Button>
      </header>
      <div className="ui-dialog-body task-stop">
        <strong>{t("停止整个“{0}”任务", task.title)}</strong>
        <p id={summaryId}>{t("将撤销当前委托、取消分派，并向相关活动轮次请求取消。执行资源以各轮终态回执为准。")}</p>
        <Textarea label={t("停止原因（选填）")} autoGrow={false}
          name="reason" rows={2} value={reason} readOnly={write.busy || unknown}
          onCompositionStart={() => { composing.current = true; }}
          onCompositionEnd={() => { composing.current = false; }}
          onChange={event => setReason(event.target.value)} />
        {showFeedback && <div ref={slotRef} className="task-stop-feedback">{!feedbackSlot && write.feedback}</div>}
        {unknown && !write.busy && <p role="status">{t("请在设置的「写入待确认」核对原停止请求。")}</p>}
      </div>
      <footer className="ui-dialog-footer">
        <Button ref={cancelButton} type="button" variant="secondary" disabled={write.busy} onClick={() => close()}>{t("取消")}</Button>
        <Button type="button" variant="destructive" disabled={write.busy || refreshing || unknown} onClick={() => void confirm()}>
          {t("确认停止任务")}
        </Button>
      </footer>
    </DialogSurface>,
    document.body,
  );
}
