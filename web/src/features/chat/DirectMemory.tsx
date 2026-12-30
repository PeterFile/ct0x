import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ApiError, errorText } from "../../api/client";
import { applyDirectMemory, previewDirectMemory, type DirectMemory, type MemorySources } from "../../api/directMemory";
import type { DirectChat } from "../../api/types";
import { t } from "../../i18n/chat";
import { Button } from "../../ui/Button";
import { formatDateTime } from "../../ui/format";
import "./direct-memory.css";

const documents = { user: "USER.md", soul: "SOUL.md", memory: "MEMORY.md" };
const titles = { add: "新增记忆", edit: "修改记忆", protect: "将记忆设为保密", remove: "忘掉这条记忆" } as const;
const results = { add: "已记住", edit: "已修改记忆", protect: "已设为保密", remove: "已从当前记忆中移除" } as const;

export type MemoryNotice = DirectMemory | { action: "saved"; operation: keyof typeof results; chat_id: string; bot_id: string };

type Attempt = { key: string; id?: string };

function ReferenceList({ memory, chat, visible, botRevision }: {
  memory: MemorySources; chat: DirectChat; visible: boolean; botRevision: number;
}) {
  const [verified, setVerified] = useState(memory.references);
  const previous = useRef({ memory, chat, visible, botRevision });
  useLayoutEffect(() => {
    const prior = previous.current;
    previous.current = { memory, chat, visible, botRevision };
    const original = memory.references;
    if (prior.memory !== memory) setVerified(original);
    if (!memory.reply_id || !original?.length) return;
    let pending: AbortController | undefined;
    const check = async () => {
      pending?.abort();
      setVerified([]);
      if (!visible || document.hidden) return;
      const controller = new AbortController();
      pending = controller;
      const latest = await previewDirectMemory(chat, {
        content: "你这次调用了哪些记忆？", reply_to_message_id: memory.reply_id,
      }, controller.signal).catch(() => undefined);
      if (controller.signal.aborted || latest?.action !== "references") return;
      setVerified(original.filter(ref => latest.references?.some(item =>
        item.kind === ref.kind && item.item_id === ref.item_id && item.revision === ref.revision &&
        item.content === ref.content && item.expires_at === ref.expires_at)));
    };
    if (!visible || document.hidden || !prior.visible || prior.botRevision !== botRevision || prior.chat !== chat) void check();
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      pending?.abort();
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [memory, chat, visible, botRevision]);

  const [lastTick, setLastTick] = useState(Date.now);
  const now = Math.max(lastTick, Date.now());
  const sources = (verified ?? []).filter(ref => !ref.expires_at || Date.parse(ref.expires_at) > now);
  const deadline = sources.reduce((next, ref) => ref.expires_at ? Math.min(next, Date.parse(ref.expires_at)) : next, Infinity);
  useEffect(() => {
    if (!Number.isFinite(deadline)) return;
    const timer = window.setTimeout(() => setLastTick(Date.now()), Math.min(deadline - Date.now(), 2147483647));
    return () => window.clearTimeout(timer);
  }, [deadline, lastTick]);

  const hidden = (memory.hidden ?? 0) + (memory.references?.length ?? 0) - sources.length;
  return <>
    {!!memory.reply_id && !sources.length && !hidden && <p>{t("这次请求没有附带记忆或 Bot 文档。")}</p>}
    {sources.map(ref => <details key={ref.item_id ?? ref.kind}>
      <summary>{documents[ref.kind]} · {ref.content.slice(0, 48)}{ref.content.length > 48 && "…"}</summary>
      <p>{ref.content}</p>
    </details>)}
    {!!hidden && <small role="status">{t("{0} 条参考已变更、失效或暂时无法核对，已隐藏原文。", hidden)}</small>}
  </>;
}

export function DirectMemoryCard({ memory, chat, stale, dismiss, done, locate, visible = true, botRevision = 0 }: {
  visible?: boolean; botRevision?: number;
  memory: MemoryNotice; chat: DirectChat; stale: boolean; dismiss: () => void; done: () => void; locate: (id: string) => void;
}) {
  const [selected, select] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [failure, fail] = useState("");
  const retry = useRef<Attempt | undefined>(undefined);
  const sending = useRef(false);
  if (memory.action === "saved") return <div className="composer-notice direct-memory">
    <div className="direct-memory-heading">
      <strong role="status">{t(results[memory.operation])}</strong>
      <Button type="button" variant="link" size="sm" onClick={dismiss}>{t("关闭")}</Button>
    </div>
  </div>;
  if (memory.action === "references") {
    return <section className="composer-notice direct-memory" aria-label={t("本轮记忆来源")}>
      <div className="direct-memory-heading">
        <strong role="status">{memory.reply_id ? t("本次请求附带的记忆") : t("这段私聊还没有可核对的回复")}</strong>
        <Button type="button" variant="link" size="sm" onClick={dismiss}>{t("关闭")}</Button>
      </div>
      {memory.reply_id && <Button type="button" variant="link" size="sm" onClick={() => memory.reply_id && locate(memory.reply_id)}>{t("查看对应回复")}</Button>}
      <ReferenceList memory={memory} chat={chat} visible={visible} botRevision={botRevision} />
    </section>;
  }
  const { action, matches = [] } = memory;
  const target = matches.length === 1 ? matches[0] : matches.find(item => item.id === selected);
  const allowed = action === "add" || !!target;
  const project = target ? target.project_id : memory.project_id;
  const scope = project ? t("仅限项目「{0}」", chat.project_name || project) : t("此 Bot 的全部项目");
  const visibility = memory.private || target?.private ? t("仅私聊可用") : t("私聊和频道可用");

  async function confirm() {
    if (sending.current || !allowed || stale && !retry.current || memory.action === "references" || memory.action === "saved") return;
    sending.current = true;
    setBusy(true);
    fail("");
    const attempt = retry.current ?? { key: crypto.randomUUID(), id: target?.id };
    try {
      await applyDirectMemory(memory, attempt.key, attempt.id);
      done();
    } catch (error) {
      if (!(error instanceof ApiError && error.status >= 400 && error.status < 500)) retry.current = attempt;
      fail(errorText(error));
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }

  return <section className="composer-notice direct-memory" aria-label={t("私聊记忆")} onKeyDown={event => {
    if (event.key !== "Escape" || busy || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    event.stopPropagation();
    event.preventDefault();
    dismiss();
  }}>
    <div className="direct-memory-heading">
      <strong role="status">{t(titles[action])}</strong>
      <Button type="button" variant="link" size="sm" autoFocus disabled={busy} onClick={dismiss}>{t("取消")}</Button>
    </div>
    {stale && !retry.current ? <p role="alert">{t("草稿已修改，请取消后重新发送。")}</p> : <>
      {action !== "add" && !matches.length && <p>{t("没有匹配的有效记忆。请换个关键词，或在 Bot 文档中查找。")}</p>}
      {matches.length > 1 ? <fieldset disabled={busy || !!retry.current}>
        <legend>{t("请选择要操作的记忆")}</legend>
        {matches.map(item => <label key={item.id}>
          <input type="radio" name="direct-memory" checked={selected === item.id} onChange={() => select(item.id)} />
          <span>{item.content} · {item.project_id ? t("当前项目") : t("所有项目")}{item.private && t(" · 仅私聊")}</span>
        </label>)}
      </fieldset> : target && <p>{target.content}</p>}
      {allowed && <>
        {memory.content && <p>{action === "edit" && t("改为 ")}{memory.content}</p>}
        <small>{scope} · {visibility}{target?.expires_at && t(" · {0} 到期", formatDateTime(target.expires_at))}</small>
        {action === "remove" && <small>{t("只移除当前记忆，保留既有聊天和文档版本。")}</small>}
        {failure && <p role="alert">{failure}</p>}
        <div className="button-row">
          <Button type="button" size="sm" variant={action === "remove" ? "destructive" : "primary"}
            disabled={busy} onClick={confirm}>
            {busy ? t("正在保存…") : retry.current ? t("重试原请求") : action === "remove" ? t("确认忘掉") : t("保存记忆")}
          </Button>
        </div>
      </>}
    </>}
  </section>;
}
