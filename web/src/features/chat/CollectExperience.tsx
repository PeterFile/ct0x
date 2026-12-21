import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ApiError, errorText, pendingWrites, projectPath, request } from "../../api/client";
import type { ExperienceInput, Message, ProjectExperience } from "../../api/types";
import { Icon } from "../../Icon";
import { formatDateTime } from "../../ui/format";
import "./collect-experience.css";

type Props = { message: Message; items: Message[]; label?: (item: Message) => string };
type Failure = { item: Message; reason: string; unknown: boolean };

export function CollectExperience(props: Props) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" className="icon-button" aria-label="收录项目经验" data-tip="收录项目经验" onClick={() => setOpen(true)}>
      <Icon name="experiences" size={16} />
    </button>
    {open && createPortal(<ExperienceSelection {...props} close={() => setOpen(false)} />, document.body)}
  </>;
}

function excerpt(item: Message) {
  return item.content.trim().replace(/\s+/g, " ").slice(0, 24);
}

export function ExperienceSelection({ message, items, label, close }: Props & { close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const active = useRef(false);
  const keys = useRef(new Map<string, string>());
  const [nearby] = useState(() => {
    const index = items.findIndex(item => item.id === message.id);
    return index === -1 ? [message] : items.slice(Math.max(0, index - 3), index + 4);
  });
  const [selected, setSelected] = useState([message.id]);
  const [saved, setSaved] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [failures, setFailures] = useState<Failure[]>([]);
  const pending = nearby.filter(item => selected.includes(item.id) && !saved.includes(item.id));
  const done = saved.length > 0 && pending.length === 0 && !failures.length && !busy;
  const restore = useRef(false);
  useEffect(() => {
    dialog.current?.showModal();
    dialog.current?.querySelector<HTMLInputElement>("input:checked")?.focus();
  }, []);

  useEffect(() => {
    if (busy || !restore.current) return;
    restore.current = false;
    const current = dialog.current;
    const target = current?.querySelector<HTMLInputElement>("[data-failed=true] input:enabled")
      ?? current?.querySelector<HTMLButtonElement>("footer .primary:enabled");
    target?.focus();
    target?.closest("label")?.scrollIntoView?.({ block: "nearest" });
  }, [busy]);

  function setFailure(failure: Failure) {
    setFailures(current => [...current.filter(entry => entry.item !== failure.item), failure]);
  }

  async function save() {
    if (active.current || !pending.length) return;
    active.current = true;
    setBusy(true);
    try {
      for (const item of pending) {
        if (!item.channel_id) {
          setFailure({ item, reason: "缺少消息来源频道", unknown: false });
          break;
        }
        const body: ExperienceInput = {
          channel_id: item.channel_id, original_message_id: item.id, task_id: item.task_id,
          problem: "频道原话 · " + new Date(item.created_at).toLocaleString("zh-CN"),
          decision: item.content, component: "项目", applicable_version: "未指定",
        };
        const path = projectPath(item.project_id) + "/project-experiences";
        const key = keys.current.get(item.id) ?? pendingWrites().find(write => write.method === "POST" && write.path === path &&
          JSON.stringify(write.body) === JSON.stringify(body))?.key ?? crypto.randomUUID();
        keys.current.set(item.id, key);
        try {
          const result = await request<ProjectExperience>(path, { method: "POST", body, key });
          if (!result?.id || result.project_id !== item.project_id || result.channel_id !== item.channel_id || result.original_message_id !== item.id) {
            setFailure({ item, reason: "回执与原消息不符，可用原请求重试。", unknown: true });
            break;
          }
          keys.current.delete(item.id);
          setFailures(current => current.filter(entry => entry.item !== item));
          setSaved(current => [...current, item.id]);
        } catch (error) {
          const unknown = !(error instanceof ApiError && error.status >= 400 && error.status < 500);
          if (!unknown) keys.current.delete(item.id);
          setFailure({ item, reason: errorText(error), unknown });
          break;
        }
      }
    } finally {
      active.current = false;
      restore.current = true;
      setBusy(false);
    }
  }

  return <dialog ref={dialog} className="ui-dialog collect-experience" aria-label="收录项目经验" onClose={close}
    onCancel={event => { if (active.current) event.preventDefault(); }}
    onClick={event => { if (!active.current && event.target === event.currentTarget) dialog.current?.close(); }}>
    <header className="ui-dialog-header">
      <h2>收录项目经验</h2>
    </header>
    <div className="ui-dialog-body">
      <p className="collect-hint">每条勾选的消息按原话保存，本频道成员可检索。<span>请勿收录凭据。</span></p>
      <div className="collect-sources">
        {nearby.map(item => {
          const complete = saved.includes(item.id);
          const similar = nearby.some(other => other !== item && excerpt(other) === excerpt(item));
          return <label key={item.id} data-failed={failures.some(entry => entry.item === item)} data-saved={complete}>
            <input type="checkbox" disabled={busy || complete} checked={selected.includes(item.id)}
              onChange={event => {
                if (!event.target.checked) setFailures(current => current.filter(entry => entry.item !== item || entry.unknown));
                setSelected(event.target.checked ? [...selected, item.id] : selected.filter(id => id !== item.id));
              }} />
            <span>
              {similar && <small>{label?.(item) ?? item.sender_id} · <time dateTime={item.created_at}>{formatDateTime(item.created_at)}</time> · #{item.sequence}</small>}
              {item.content}
              {complete && <small>已收录</small>}
            </span>
          </label>;
        })}
      </div>
      {!!failures.length && <div role="alert">{failures.map(({ item, unknown, reason }) =>
        <p key={item.id}>第 {nearby.indexOf(item) + 1} 条{unknown ? "收录结果未确认" : "收录失败"}：{reason}</p>)}</div>}
    </div>
    <footer className="ui-dialog-footer">
      {saved.length > 0 && <span role="status">已收录 {saved.length} 条项目经验</span>}
      <button type="button" className={done ? "primary" : undefined} disabled={busy} onClick={() => dialog.current?.close()}>
        {done ? "完成" : saved.length ? "关闭，保留已收录项" : "取消"}
      </button>
      {!done && <button type="button" className="primary" disabled={busy || !pending.length} onClick={() => void save()}>
        {busy ? "正在收录…" : `确认收录 ${pending.length} 条`}
      </button>}
    </footer>
  </dialog>;
}
