import { t } from "../../i18n/remote";
import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api, ApiError, channelPath, query, readPages, request } from "../../api/client";
import { directChatsPath, directPath } from "../../api/directChats";
import type { AgentRun, Channel, ChatBranch, ConversationItem, DirectActivity, DirectChat, Page, Project } from "../../api/types";
import { Icon } from "../../Icon";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatShortDateTime } from "../../ui/format";
import { history, inChat } from "../chat/history";
import { MessageContent } from "../chat/MessageContent";
import { runStates } from "../operations/tasks";
import { useForeground } from "./useForeground";

type Chat = Pick<DirectChat, "id" | "title" | "bot_id" | "bot_name" | "project_name" | "read_only"> & {
  branch?: Pick<ChatBranch, "source_title" | "anchor_message_id">;
};
type Item = Pick<ConversationItem, "pinned" | "direct_chat_id"> & {
  channel?: Pick<Channel, "id" | "project_id" | "name" | "archived_at">;
};
type Run = Pick<AgentRun, "id" | "state" | "member_name">;
type Row = { path: string; title: string; detail: string; pinned: boolean } & (
  { chat: Chat; channel?: never; authors: ReadonlyMap<string, string> } | { chat?: never; channel: NonNullable<Item["channel"]> }
);

async function conversations(signal: AbortSignal) {
  const [index, projects, chats] = await Promise.all([
    request<{ items: Item[] }>(api + "/conversations", { signal }),
    readPages<Pick<Project, "id" | "name">>(api + "/projects", signal),
    readPages<Chat>(directChatsPath, signal),
  ]);
  const names = new Map(projects.map(p => [p.id, p.name]));
  const direct = new Map(chats.map(chat => [chat.id, chat]));
  const authors = new Map(chats.map(chat => [chat.bot_id, chat.bot_name]));
  const rows: Row[] = [];
  for (const { pinned = false, channel, direct_chat_id } of index.items ?? []) {
    if (channel) {
      const path = channelPath({ project_id: channel.project_id, channel_id: channel.id });
      const detail = [names.get(channel.project_id), channel.archived_at ? t("已归档") : t("频道")].filter(Boolean).join(" · ");
      rows.push({ path, channel, pinned, title: channel.name, detail });
    } else {
      const chat = direct_chat_id && direct.get(direct_chat_id);
      if (!chat) continue;
      const detail = [chat.project_name, chat.branch ? t("分支") : t("私聊"), chat.bot_name, chat.read_only && t("历史")].filter(Boolean).join(" · ");
      rows.push({ path: directPath(chat.id), chat, authors, pinned, title: chat.title, detail });
    }
  }
  return rows.sort((a, b) => Number(b.pinned) - Number(a.pinned));
}

export function ReadOnlyWorkspace({ renderHost, onHosts }: { renderHost: (offline: boolean) => ReactNode; onHosts: () => void }) {
  const [selection, select] = useState("");
  const { data, error, refresh } = useForeground(conversations, 15000, true);
  const current = data?.find(row => row.path === selection);
  const trigger = useRef<HTMLButtonElement>(null);
  return <main className="client-workspace" data-selected={!!current}>
    <aside>
      <header><h1>{t("只读会话")}</h1><Button variant="link" onClick={onHosts}>{t("切换主机")}</Button></header>
      {renderHost(!!error)}
      <nav aria-label={t("会话")}>
        {error && data && <p role="status">{t("{0}。当前内容可能已过期。", error)}</p>}
        {error && !data ? <EmptyState compact variant="error" title={error} primaryAction={{ label: t("重试"), onClick: refresh }} />
          : !data ? <p role="status">{t("正在读取会话…")}</p> : !data.length ? <EmptyState compact title={t("暂无会话")} />
          : data.map(row => <Button key={row.path} variant="link" className="client-row" aria-current={row === current ? "page" : undefined}
            onClick={event => { trigger.current = event.currentTarget; select(row.path); }}>
            <Icon name={row.channel ? "hash" : row.chat.branch ? "reply" : "thread"} size={16} />
            <span>{row.title}<small>{row.detail}</small></span>
            {row.pinned && <Icon name="pin" size={14} />}
          </Button>)}
      </nav>
    </aside>
    {current ? <Reader key={current.path} row={current} back={() => {
      select("");
      requestAnimationFrame(() => trigger.current?.focus());
    }} /> : <div className="client-center"><EmptyState title={t("选择会话查看消息")} description={t("仅可查看主机上的会话和运行状态。")} /></div>}
  </main>;
}

async function readActivity(path: string, signal: AbortSignal) {
  const activity = await request<DirectActivity>(path + "/activity", { signal });
  return { status: activity.state === "queued" ? t("排队中") : activity.state ? runStates[activity.state] : t("暂无运行"),
    text: activity.state === "running" ? activity.text : undefined };
}

async function readRuns(project_id: string, channel_id: string, signal: AbortSignal) {
  const path = query(api + "/me/agent-runs", { project_id, channel_id, limit: 5 });
  const { items } = await request<Page<Run>>(path, { signal });
  const active = items?.filter(run => ["starting", "running", "cancel_requested"].includes(run.state)) ?? [];
  const runs = active.length ? active : items?.slice(0, 1);
  return { status: runs?.map(run => [run.member_name, runStates[run.state]].filter(Boolean).join(" ")).join(" · ") || t("暂无运行"),
    text: undefined };
}

function Reader({ row, back }: { row: Row; back: () => void }) {
  const { path, channel, chat } = row;
  const [before, setBefore] = useState("");
  const project = channel?.project_id;
  const id = channel?.id;
  const load = useCallback(async (signal: AbortSignal) => {
    const [messages, activity] = await Promise.all([
      history(path + "/messages", { before }, signal),
      project && id ? readRuns(project, id, signal) : readActivity(path, signal),
    ]);
    const items = messages.items ?? [];
    if (items.some(message => !inChat(message, path))) {
      throw new ApiError(409, { code: "conflict", message: t("消息与所选会话不符。") });
    }
    return { items: items.sort((a, b) => a.sequence - b.sequence), older: messages.next_cursor, before, ...activity };
  }, [path, project, id, before]);
  const { data, error, refresh } = useForeground(load, 4000, true);
  const timeline = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  useLayoutEffect(() => {
    if (data && follow.current && timeline.current) timeline.current.scrollTop = timeline.current.scrollHeight;
  }, [data]);
  useLayoutEffect(() => { timeline.current?.focus(); }, []);
  const page = (cursor: string) => { follow.current = true; setBefore(cursor); };
  return <section className="client-reader" aria-label={row.title}>
    <header>
      <Button variant="icon" aria-label={t("返回会话列表")} onClick={back}><Icon name="back" size={18} /></Button>
      <h2>{row.title}</h2><small>{row.detail}</small>
    </header>
    <div role="region" aria-label={t("消息时间线")} tabIndex={0} ref={timeline} onScroll={event => {
      const el = event.currentTarget;
      follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 32;
    }}>
      {error && data?.before !== before ? <EmptyState variant="error" title={error} primaryAction={{ label: t("重试"), onClick: refresh }} />
        : !data || data.before !== before ? <p role="status">{t("正在读取消息…")}</p> : <>
          {chat?.branch && <p>{t("分支来源 · {0}", chat.branch.source_title)}</p>}
          {data.older && <Button variant="link" onClick={() => page(data.older)}>{t("查看更早消息")}</Button>}
          {!data.items.length && <EmptyState title={t("暂无消息")} />}
          {data.items.map(message => <article key={message.id}>
            <strong>{message.inherited_author || (message.sender_id === "user" ? t("我") : message.source_kind === "platform" ? t("系统") : row.chat ? row.authors.get(message.sender_id) || message.sender_id : message.sender_id)}</strong>
            <time dateTime={message.created_at}>{formatShortDateTime(message.created_at)}</time>
            <MessageContent staticLinks path={path} content={message.content} />
          </article>)}
          {before && <Button variant="outline" onClick={() => page("")}>{t("返回最新消息")}</Button>}
        </>}
    </div>
    <footer role="status"><Icon name="runs" size={16} />
      <span>{error ? data ? t("{0}。当前内容可能已过期。", error) : t("运行状态不可用") : data?.status || t("正在读取运行状态…")}</span>
      {!error && data?.text && <p>{data.text}</p>}
    </footer>
  </section>;
}
