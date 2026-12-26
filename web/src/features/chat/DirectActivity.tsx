import { useEffect, useReducer, useRef, useState } from "react";
import { errorText, pendingWrites, request } from "../../api/client";
import { directPath } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import type { DirectActivity as Activity, DirectChat, Message } from "../../api/types";
import { Avatar, MemberName } from "../../Avatar";
import type { useTimeline } from "./history";
import { MessageContent, type PreviewReference } from "./MessageContent";

const statuses = {
  queued: "排队中", starting: "正在启动", running: "生成中", succeeded: "已结束",
  failed: "执行失败", aborted: "执行中断", unknown: "执行结果未知",
};

export function DirectActivity({ chat, revision, visible, refresh, onPreview }: {
  chat: DirectChat; revision: number; visible: boolean; refresh: () => void; onPreview: (preview: PreviewReference) => void;
}) {
  const path = directPath(chat.id);
  const [tick, poll] = useReducer(value => value + 1, 0);
  const { data, error } = useQuery<Activity>(visible ? path + "/activity" : "", revision + tick);
  const state = data?.state;
  const active = state === "queued" || state === "starting" || state === "running";
  const running = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!data || error) return;
    if (running.current && (!active || running.current !== data.turn_id)) refresh();
    running.current = active ? data.turn_id : undefined;
    if (!active) return;
    const timer = window.setTimeout(poll, 500);
    return () => window.clearTimeout(timer);
  }, [data, active, error, refresh]);
  if (!visible || !error && (!state || state === "succeeded")) return null;
  return <section className="live-activity" aria-label="当前运行">
    {error && <p className="history-state" role="alert">私聊活动读取失败，{error} <button type="button" className="button-link" onClick={poll}>重新读取</button></p>}
    {state && state !== "succeeded" && <article className="live-run" data-turn={data.turn_id} data-state={state} data-compact={!data.text}>
      <div>
        <header>
          <span className="message-heading">
            {data.text && <Avatar id={chat.bot_id} size={32} />}
            <span className="message-author">
              <MemberName id={chat.bot_id} tinted>{chat.bot_name}</MemberName>
              <small role="status">{error ? "上次状态" : statuses[state]}</small>
            </span>
          </span>
        </header>
        {data.text && <MessageContent content={data.text} path={path} onPreview={onPreview} />}
        {data.reason && <p role="alert" className="live-reason">{data.reason}</p>}
      </div>
    </article>}
  </section>;
}

export function DirectRead({ chat, timeline, messages, refresh }: {
  chat: DirectChat; timeline: ReturnType<typeof useTimeline>; messages: Message[]; refresh: () => void;
}) {
  const { list, attentive, reading } = timeline;
  const path = directPath(chat.id) + "/read";
  const through = useRef(0);
  const [error, setError] = useState("");
  const { first_unread_message_id: first, unread } = chat;
  useEffect(() => {
    const node = list.current;
    if (!attentive || !node || !unread || !first) return;
    const start = messages.findIndex(message => message.id === first);
    if (start === -1) return;
    const candidates = new Map(messages.slice(start).map(message => [message.id, message]));
    function mark(message: Message) {
      if (message.sequence <= through.current) return;
      through.current = message.sequence;
      const body = { through_message_id: message.id };
      if (pendingWrites().some(write => write.path === path && (write.body as DirectChat)?.through_message_id === message.id)) {
        setError("已读位置待确认，请到「写入待确认」核对。");
        return;
      }
      void request(path, { method: "POST", body }).then(() => {
        setError("");
        refresh();
      }, reason => setError("已读位置更新失败，" + errorText(reason)));
    }
    if (typeof IntersectionObserver === "undefined") {
      if (reading) mark(messages.at(-1)!);
      return;
    }
    const observer = new IntersectionObserver(entries => {
      let last: Message | undefined;
      for (const entry of entries) {
        if (!entry.isIntersecting || !entry.intersectionRect.height) continue;
        const message = candidates.get((entry.target as HTMLElement).dataset.message!);
        if (message && (!last || message.sequence > last.sequence)) last = message;
      }
      if (last && node?.isConnected && !document.hidden && document.hasFocus() && !document.querySelector("dialog[open]")) mark(last);
    }, { root: node });
    for (const row of node.querySelectorAll<HTMLElement>("[data-message]")) {
      if (candidates.has(row.dataset.message!)) observer.observe(row);
    }
    return () => observer.disconnect();
  }, [attentive, reading, list, first, unread, messages, path, refresh]);
  return error && unread ? <p role="alert" className="history-state">{error}</p> : null;
}
