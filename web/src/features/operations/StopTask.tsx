import { useRef, useState, useSyncExternalStore } from "react";
import { Icon } from "../../Icon";
import { pendingWrites, subscribeJournal } from "../../api/client";
import type { Task } from "../../api/types";
import type { TaskDrafts } from "./task-draft";
import type { Write } from "./shared";
import { taskStates } from "./task-status";

export function StopTask({ task, path, write, refreshing, drafts }: {
  task: Task; path: string; write: Write; refreshing: boolean; drafts: TaskDrafts;
}) {
  const [reason, setReason] = useState("");
  const details = useRef<HTMLDetailsElement>(null);
  const summary = useRef<HTMLElement>(null);
  const composing = useRef(false);
  const input = useSyncExternalStore(drafts.subscribe, () => drafts.inputs.get(path + "/work-inputs"));
  const endpoint = path + "/cancel";
  const pending = () => pendingWrites().some(entry => entry.path === endpoint && entry.method === "POST");
  const unknown = useSyncExternalStore(subscribeJournal, pending);

  function close() {
    if (details.current) details.current.open = false;
    summary.current?.focus();
  }

  async function confirm() {
    if (write.busy || refreshing || composing.current || pending()) return;
    const message = reason.trim();
    const receipt = await write.send<Task>(endpoint, "POST", message ? { reason: message } : {},
      result => `任务状态：${taskStates[result.status]}。执行资源以各轮终态回执为准，工作树状态请查执行记录。`);
    if (!receipt) requestAnimationFrame(() => {
      const section = details.current;
      if (!section?.open || !section.getClientRects().length) return;
      if (document.activeElement === document.body || section.contains(document.activeElement)) {
        section.querySelector(".task-stop")?.scrollIntoView({ block: "nearest" });
      }
    });
  }

  return <details ref={details} className="task-danger-disclosure"
    onToggle={event => {
      if (event.currentTarget.open) event.currentTarget.scrollIntoView?.({ block: "nearest" });
    }} onKeyDown={event => {
      if (event.key !== "Escape" || event.nativeEvent.isComposing || composing.current || event.nativeEvent.keyCode === 229) return;
      event.preventDefault();
      event.stopPropagation();
      close();
    }}>
    <summary className="danger" ref={summary}><Icon name="stop" size={16} />停止任务
      {unknown && !write.busy && <small>待确认</small>}
    </summary>
    <div className="task-stop">
      <strong>停止整个“{task.title}”任务</strong>
      <p>将撤销当前委托、取消分派，并向相关活动轮次请求取消。执行资源以各轮终态回执为准，工作树状态另查。</p>
      <p className="muted">只取消一轮，请在「执行记录与工作树」中选择对应执行。</p>
      {input && <p data-tone="warning">有未提交的工作输入，停止前请回看。</p>}
      <label>停止原因 · 选填
        <textarea name="reason" rows={2} value={reason} readOnly={write.busy || unknown}
          onCompositionStart={() => { composing.current = true; }}
          onCompositionEnd={() => { composing.current = false; }}
          onChange={event => setReason(event.target.value)} />
      </label>
      {unknown && !write.busy && <p role="status">请在设置的「写入待确认」核对原停止请求。</p>}
      <div className="button-row">
        <button type="button" className="button-secondary" onClick={close}>收起</button>
        <button type="button" className="danger-solid" disabled={write.busy || refreshing || unknown} onClick={() => void confirm()}>
          确认停止任务
        </button>
      </div>
    </div>
  </details>;
}
