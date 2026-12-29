import { t } from "../../i18n/chat";
import { useLayoutEffect, useRef, useState } from "react";
import { ApiError, errorText, pendingWrites, projectPath, request } from "../../api/client";
import type { ExperienceInput, Message } from "../../api/types";
import { Button } from "../../ui/Button";
import { Dialog, useDialogExit } from "../../ui/Dialog";
import { formatDateTime } from "../../ui/format";
import "./collect-experience.css";

type Props = { message: Message; items: Message[]; label?: (item: Message) => string };
type Failure = { item: Message; reason: string; unknown: boolean };

function excerpt(item: Message) {
  return item.content.trim().replace(/\s+/g, " ").slice(0, 24);
}

export function ExperienceSelection({ message, items, label, close, returnFocus }: Props & { close: () => void; returnFocus?: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const layer = useDialogExit(close);
  const primary = useRef<HTMLButtonElement>(null);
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
  useLayoutEffect(() => {
    dialog.current?.querySelector<HTMLInputElement>("input:checked")?.focus();
  }, []);

  useLayoutEffect(() => {
    if (busy || !restore.current) return;
    restore.current = false;
    const current = dialog.current;
    const target = current?.querySelector<HTMLInputElement>("[data-failed=true] input:enabled")
      ?? primary.current;
    target?.focus();
    target?.closest("label")?.scrollIntoView?.({ block: "nearest" });
  }, [busy, failures, saved]);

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
          setFailure({ item, reason: t("缺少消息来源频道"), unknown: false });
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
          await request(path, { method: "POST", body, key });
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

  return <Dialog {...layer} ref={dialog} className="collect-experience" title={t("收录项目经验")} closeLabel={false}
    busy={busy} onClose={returnFocus} onDismiss={() => { if (!active.current) layer.onDismiss(); }}
    footer={<>
      {saved.length > 0 && <span role="status">{t("已收录 {0} 条项目经验", saved.length)}</span>}
      {!done && <Button variant="secondary" disabled={busy} onClick={layer.onDismiss}>
        {saved.length ? t("关闭，保留已收录项") : t("取消")}
      </Button>}
      <Button ref={primary} disabled={busy || !done && !pending.length} loading={busy} onClick={done ? layer.onDismiss : () => void save()}>
        {done ? t("完成") : busy ? t("正在收录…") : t("确认收录 {0} 条", pending.length)}
      </Button>
    </>}>
    <p className="collect-hint">{t("每条勾选的消息按原话保存，本频道成员可检索。")}<span>{t("请勿收录凭据。")}</span></p>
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
            {similar && <small>{label?.(item) ?? item.sender_id} <time dateTime={item.created_at}>{formatDateTime(item.created_at)}</time> #{item.sequence}</small>}
            {item.content}
            {complete && <small>{t("已收录")}</small>}
          </span>
        </label>;
      })}
    </div>
    {!!failures.length && <div role="alert">{failures.map(({ item, unknown, reason }) =>
      <p key={item.id}>{t("第 {0} 条{1}：{2}", nearby.indexOf(item) + 1, unknown ? t("收录结果未确认") : t("收录失败"), reason)}</p>)}</div>}
  </Dialog>;
}
