import { useState } from "react";
import { Avatar, identityColor } from "../../Avatar";
import { Icon } from "../../Icon";
import { query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Member, Message, Page } from "../../api/types";
import { plainMessageExcerpt } from "./MessageContent";
import "./history-search.css";

const sourceLabels: Record<Message["source_kind"], string> = {
  local_user_chat: "你", local_user_policy: "用户策略", member: "成员", platform: "平台", unknown: "来源未知",
};
const timestamp = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "short" });

function excerpt(content: string, search: string) {
  const text = plainMessageExcerpt(content);
  const match = search ? text.toLowerCase().indexOf(search.toLowerCase()) : -1;
  if (match < 0) return text.length > 240 ? text.slice(0, 240) + "…" : text;
  const start = Math.max(0, match - 80);
  const end = match + search.length;
  return <>{start > 0 && "…"}{text.slice(start, match)}<mark>{text.slice(match, end)}</mark>
    {text.slice(end, end + 160)}{text.length > end + 160 && "…"}</>;
}

export function HistorySearch({ path, revision, onJump, members, channelName }: {
  path: string; revision: number; onJump: (id: string) => void; members?: Member[]; channelName?: string;
}) {
  const [search, setSearch] = useState<string>();
  const [before, setBefore] = useState("");
  const [previous, setPrevious] = useState<string[]>([]);
  const { data, error } = useQuery<Page<Message>>(search === undefined ? "" : query(`${path}/history`, { q: search, before, limit: 50 }), revision);

  return <div className="ws-stack history-search">
    <form role="search" onSubmit={event => {
      event.preventDefault();
      const fields = new FormData(event.currentTarget);
      setSearch(String(fields.get("q") ?? "").trim());
      setPrevious([]);
      setBefore("");
    }}>
      <input name="q" type="search" aria-label="搜索历史" placeholder="搜索频道消息" autoFocus />
      <button className="icon-button" aria-label="搜索" title="搜索"><Icon name="search" size={18} /></button>
    </form>
    {error && <p role="alert">{error}</p>}
    {search === undefined ? <div className="history-empty">
      <Icon name="search" size={36} />
      <p>在本频道内搜索</p>
      <span>输入关键词，或直接搜索查看最近的消息。</span>
    </div> : !data && !error && <p role="status">正在搜索…</p>}
    {data && <>
      {data.items?.length ? <>
        <p role="status">{before || data.next_cursor ? "本页 " : ""}{data.items.length} 条结果</p>
        {channelName && <h3><Icon name="hash" size={16} />{channelName}</h3>}
        {data.items.map(message => {
          const { source_kind: source, sender_id: sender } = message;
          const kind = source === "member" ? "member" : source === "local_user_chat" || source === "local_user_policy" ? "user" : "system";
          const name = kind === "member" ? members?.find(member => member.id === sender)?.name : undefined;
          return <button key={message.id} className="history-hit" onClick={() => onJump(message.id)}>
            <Avatar id={sender} size={34} kind={kind} />
            <span>
              <span className="history-author">
                <strong style={{ color: kind === "member" ? identityColor(sender) : undefined }}>{name || sourceLabels[source]}</strong>
                <time dateTime={message.created_at}>{timestamp.format(new Date(message.created_at))}</time>
              </span>
              <span className="history-excerpt">{excerpt(message.content, search ?? "")}</span>
            </span>
            <span className="history-jump">跳转</span>
          </button>;
        })}
      </> : <div className="history-empty">
        <Icon name="search" size={36} />
        <p role="status">没有匹配消息。</p>
      </div>}
      {(!!previous.length || data.next_cursor) && <div className="button-row">
        {!!previous.length && <button onClick={() => { setBefore(previous.at(-1) ?? ""); setPrevious(previous.slice(0, -1)); }}>上一页</button>}
        {data.next_cursor && <button onClick={() => { setPrevious([...previous, before]); setBefore(data.next_cursor); }}>下一页</button>}
      </div>}
    </>}
  </div>;
}
