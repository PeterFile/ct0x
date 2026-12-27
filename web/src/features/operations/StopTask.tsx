import { useId, useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../Icon";
import { pendingWrites, subscribeJournal } from "../../api/client";
import type { Task } from "../../api/types";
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
  const dialog = useRef<HTMLDialogElement>(null);
  const cancelButton = useRef<HTMLButtonElement>(null);
  const slotRef = useRef<HTMLDivElement>(null);
  const summaryId = useId();
  const composing = useRef(false);
  const closed = useRef(true);
  const succeeded = useRef(false);
  const endpoint = path + "/cancel";
  const pending = () => pendingWrites().some(entry => entry.path === endpoint && entry.method === "POST");
  const unknown = useSyncExternalStore(subscribeJournal, pending);
  const showFeedback = open && write.path === endpoint && !!write.feedback;

  useLayoutEffect(() => {
    if (!open) return;
    closed.current = false;
    succeeded.current = false;
    const element = dialog.current;
    if (element && !element.open) {
      element.showModal();
      cancelButton.current?.focus({ preventScroll: true });
    }
  }, [open]);

  useLayoutEffect(() => {
    if (!feedbackSlot || !showFeedback) return;
    const node = slotRef.current;
    if (!node) return;
    feedbackSlot(node);
    return () => feedbackSlot(null);
  }, [feedbackSlot, showFeedback]);

  function handleClose() {
    if (closed.current) return;
    closed.current = true;
    composing.current = false;
    if (!succeeded.current && write.path === endpoint && !write.busy && !write.confirmed) {
      write.dismiss();
    }
    onClose();
    returnFocusRef?.current?.focus({ preventScroll: true });
  }

  function close(force = false) {
    if (!force && write.busy) return;
    const element = dialog.current;
    if (element?.open) element.close();
    else handleClose();
  }

  async function confirm() {
    if (write.busy || refreshing || composing.current || pending()) return;
    const message = reason.trim();
    const receipt = await write.send<Task>(endpoint, "POST", message ? { reason: message } : {},
      result => `任务状态：${taskStates[result.status]}。执行资源以各轮终态回执为准。`);
    if (receipt) {
      succeeded.current = true;
      setReason("");
      close(true);
    }
  }

  if (!open) return null;

  return createPortal(
    <dialog
      ref={dialog}
      className="ui-dialog task-stop-dialog"
      aria-label="停止任务"
      aria-describedby={summaryId}
      onClose={event => {
        if (event.currentTarget === event.target) handleClose();
      }}
      onCancel={event => {
        event.preventDefault();
        if (!composing.current) close();
      }}
      onClick={event => {
        if (event.target === event.currentTarget) close();
      }}
      onKeyDown={event => {
        if (event.key !== "Escape") return;
        event.stopPropagation();
        if (event.nativeEvent.isComposing || composing.current || event.nativeEvent.keyCode === 229) {
          event.preventDefault();
          return;
        }
        event.preventDefault();
        close();
      }}
    >
      <header className="ui-dialog-header">
        <h3>停止任务</h3>
        <Button type="button" variant="icon" aria-label="关闭停止任务" disabled={write.busy} onClick={() => close()}>
          <Icon name="close" size={16} />
        </Button>
      </header>
      <div className="ui-dialog-body task-stop">
        <strong>停止整个“{task.title}”任务</strong>
        <p id={summaryId}>将撤销当前委托、取消分派，并向相关活动轮次请求取消。执行资源以各轮终态回执为准。</p>
        <Textarea label="停止原因（选填）" autoGrow={false}
          name="reason" rows={2} value={reason} readOnly={write.busy || unknown}
          onCompositionStart={() => { composing.current = true; }}
          onCompositionEnd={() => { composing.current = false; }}
          onChange={event => setReason(event.target.value)} />
        {showFeedback && <div ref={slotRef} className="task-stop-feedback">{!feedbackSlot && write.feedback}</div>}
        {unknown && !write.busy && <p role="status">请在设置的「写入待确认」核对原停止请求。</p>}
      </div>
      <footer className="ui-dialog-footer">
        <Button ref={cancelButton} type="button" variant="secondary" disabled={write.busy} onClick={() => close()}>取消</Button>
        <Button type="button" variant="destructive" disabled={write.busy || refreshing || unknown} onClick={() => void confirm()}>
          确认停止任务
        </Button>
      </footer>
    </dialog>,
    document.body,
  );
}
