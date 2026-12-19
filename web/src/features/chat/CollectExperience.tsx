import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { errorText, projectPath, request } from "../../api/client";
import type { ExperienceInput, Message } from "../../api/types";
import { Icon } from "../../Icon";
import "./collect-experience.css";

type Props = { message: Message; items: Message[] };

export function CollectExperience({ message, items }: Props) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" className="icon-button" aria-label="收录项目经验" data-tip="收录项目经验" onClick={() => setOpen(true)}>
      <Icon name="experiences" size={16} />
    </button>
    {open && createPortal(<ExperienceSelection message={message} items={items} close={() => setOpen(false)} />, document.body)}
  </>;
}

export function ExperienceSelection({ message, items, close }: Props & { close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [nearby] = useState(() => {
    const index = items.findIndex(item => item.id === message.id);
    return index === -1 ? [message] : items.slice(Math.max(0, index - 3), index + 4);
  });
  const [selected, setSelected] = useState([message.id]);
  const [saved, setSaved] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const pending = nearby.filter(item => selected.includes(item.id) && !saved.includes(item.id));
  const done = saved.length > 0 && pending.length === 0 && !failure;
  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  async function save() {
    setBusy(true);
    setFailure("");
    try {
      for (const item of pending) {
        if (!item.channel_id) throw new Error("缺少消息来源频道");
        const body: ExperienceInput = {
          channel_id: item.channel_id, original_message_id: item.id, task_id: item.task_id,
          problem: "频道原话 · " + new Date(item.created_at).toLocaleString("zh-CN"),
          decision: item.content, component: "项目", applicable_version: "未指定",
        };
        await request(projectPath(item.project_id) + "/project-experiences", { method: "POST", body });
        setSaved(current => [...current, item.id]);
      }
    } catch (error) {
      setFailure(errorText(error));
    } finally {
      setBusy(false);
    }
  }

  return <dialog ref={dialog} className="ui-dialog collect-experience" aria-label="收录项目经验" onClose={close}
    onCancel={event => { if (busy) event.preventDefault(); }}
    onClick={event => { if (!busy && event.target === event.currentTarget) dialog.current?.close(); }}>
    <header className="ui-dialog-header">
      <h2>收录项目经验</h2>
      <button type="button" className="icon-button" disabled={busy} aria-label="关闭" data-tip="关闭" onClick={() => dialog.current?.close()}>
        <Icon name="close" />
      </button>
    </header>
    <div className="ui-dialog-body">
      <p className="collect-hint">每条勾选的消息按原话保存，本频道成员可检索。请勿收录凭据。</p>
      <div className="collect-sources">
        {nearby.map(item => <label key={item.id}>
          <input type="checkbox" disabled={busy || saved.includes(item.id)} checked={selected.includes(item.id)}
            onChange={event => setSelected(event.target.checked ? [...selected, item.id] : selected.filter(id => id !== item.id))} />
          <span>{item.content}</span>
        </label>)}
      </div>
      {saved.length > 0 && <p role="status">已收录 {saved.length} 条项目经验</p>}
      {failure && <p role="alert">{failure}</p>}
    </div>
    <footer className="ui-dialog-footer">
      <button type="button" className={done ? "primary" : undefined} disabled={busy} onClick={() => dialog.current?.close()}>{saved.length ? "完成" : "取消"}</button>
      {!done && <button type="button" className="primary" disabled={busy || !pending.length} onClick={() => void save()}>
        {busy ? "正在收录…" : `确认收录 ${pending.length} 条`}
      </button>}
    </footer>
  </dialog>;
}
