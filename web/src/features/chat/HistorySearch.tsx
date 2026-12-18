import { memo, useEffect, useLayoutEffect, useReducer, useRef, useState, type Ref } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Member, Message, Page, Task } from "../../api/types";
import { plainMessageExcerpt } from "./MessageContent";
import "./history-search.css";

const sourceLabels: Record<Message["source_kind"], string> = {
  local_user_chat: "你", local_user_policy: "你", member: "成员", platform: "平台", unknown: "来源未知",
};
const timestamp = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "short" });

const Excerpt = memo(function Excerpt({ content, search }: { content: string; search: string }) {
  const text = plainMessageExcerpt(content);
  const match = search ? text.toLowerCase().indexOf(search.toLowerCase()) : -1;
  if (match < 0) return text.length > 240 ? text.slice(0, 240) + "…" : text;
  const start = Math.max(0, match - 80);
  const end = match + search.length;
  return <>{start > 0 && "…"}{text.slice(start, match)}<mark>{text.slice(match, end)}</mark>
    {text.slice(end, end + 160)}{text.length > end + 160 && "…"}</>;
});

type SearchPage = { search: string; cursors: string[] };
export type HistorySession = { input?: string; page?: SearchPage; scrollTop?: number; selected?: string; revealSelected?: boolean; ticket?: number };

export function HistorySearch({ path, revision, onJump, onLocate, tasks, members, channelName, inputRef, sessions, embedded, request, onClose }: {
  path: string; revision: number; onJump: (id: string) => void; members?: Member[]; channelName?: string;
  onLocate?: (message: Message) => void; tasks?: ReadonlyMap<string, Task>;
  inputRef?: Ref<HTMLInputElement>; sessions?: Map<string, HistorySession>;
  embedded?: boolean; request?: { term: string; ticket: number }; onClose?: () => void;
}) {
  const [initial] = useState(() => sessions?.get(path));
  const [initialRequest] = useState(() => request && request.ticket !== initial?.ticket ? request : undefined);
  const [page, setPage] = useState<SearchPage | undefined>(() => initialRequest ? { search: initialRequest.term, cursors: [] } : initial?.page);
  const [attempt, retry] = useReducer(n => n + 1, 0);
  const results = useRef<HTMLDivElement>(null);
  const handledTicket = useRef<number | undefined>(initialRequest?.ticket ?? initial?.ticket);
  const restored = !initialRequest && initial?.page === page ? initial : undefined;
  const search = page?.search;
  const before = page?.cursors.at(-1);
  const url = search === undefined ? "" : query(`${path}/history`, { q: search, before, limit: 50 });
  const { data, error } = useQuery<Page<Message>>(url, revision + attempt);

  function remember(values: HistorySession) {
    if (sessions) sessions.set(path, { ...sessions.get(path), ...values });
  }

  function show(next: SearchPage, ticket?: number) {
    remember({ page: next, scrollTop: 0, selected: undefined, revealSelected: false, ...(ticket === undefined ? {} : { ticket }) });
    setPage(next);
  }

  useLayoutEffect(() => {
    if (!initialRequest || !sessions) return;
    if (sessions.get(path)?.ticket === initialRequest.ticket) return;
    sessions.set(path, {
      ...sessions.get(path),
      page: { search: initialRequest.term, cursors: [] },
      scrollTop: 0,
      selected: undefined,
      revealSelected: false,
      ticket: initialRequest.ticket,
    });
  }, [initialRequest, path, sessions]);

  useEffect(() => {
    if (!request || request.ticket === handledTicket.current) return;
    handledTicket.current = request.ticket;
    if (request.term === search && !before) retry();
    show({ search: request.term, cursors: [] }, request.ticket);
  }, [request, search, before]);

  const ready = !!data;
  useLayoutEffect(() => {
    const list = results.current;
    if (!list || !ready) return;
    list.scrollTop = restored?.scrollTop ?? 0;
    if (restored?.revealSelected) list.querySelector('[aria-current="true"]')?.scrollIntoView?.({ block: "nearest" });
  }, [ready, restored, page]);

  return <div className="history-search" data-embedded={embedded || undefined}>
    {embedded ? <header className="history-header">
      <p role="status">{data ? `${before || data.next_cursor ? "本页 " : ""}${data.items?.length ?? 0} 条结果`
        : search !== undefined && !error ? "正在搜索…" : "搜索结果"}</p>
      {onClose && <button type="button" className="icon-button" aria-label="关闭详情" title="关闭详情" onClick={onClose}><Icon name="close" size={16} /></button>}
    </header> : <form role="search" onSubmit={event => {
      event.preventDefault();
      const input = String(new FormData(event.currentTarget).get("q") ?? "");
      const term = input.trim();
      if (term === search && !before) retry();
      show({ search: term, cursors: [] });
    }}>
      <input ref={inputRef} name="q" type="search" aria-label="搜索历史" placeholder="搜索频道消息" autoFocus
        defaultValue={initial?.input} onChange={event => remember({ input: event.currentTarget.value })} />
      <button className="icon-button" aria-label="搜索" title="搜索"><Icon name="search" size={18} /></button>
    </form>}
    <div ref={results} className="history-results ws-stack" role="region" aria-label="搜索结果"
      onScroll={event => { if (data) remember({ scrollTop: event.currentTarget.scrollTop, revealSelected: false }); }}>
      {error && <div className="button-row"><p role="alert">{error}</p><button onClick={retry}>重试搜索</button></div>}
      {search === undefined ? <div className="history-empty">
        <Icon name="search" size={36} />
        <p>在本频道内搜索</p>
        <span>输入关键词，或直接搜索查看最近的消息。</span>
      </div> : !data && !error && !embedded && <p role="status">正在搜索…</p>}
      {data && <>
        {data.items?.length ? <>
          {!embedded && <p role="status">{before || data.next_cursor ? "本页 " : ""}{data.items.length} 条结果</p>}
          {channelName && <h3><Icon name="hash" size={16} />{channelName}</h3>}
          {data.items.map(message => {
            const { source_kind: source, sender_id: sender } = message;
            const kind = source === "member" ? "member" : source === "local_user_chat" || source === "local_user_policy" ? "user" : "system";
            const name = kind === "member" ? members?.find(member => member.id === sender)?.name : undefined;
            return <button key={message.id} className="history-hit" aria-current={restored?.selected === message.id || undefined}
              onClick={() => {
                remember({ selected: message.id, scrollTop: results.current?.scrollTop, revealSelected: true });
                if (onLocate) onLocate(message);
                else onJump(message.id);
              }}>
              <Avatar id={sender} size={34} kind={kind} />
              <span>
                <span className="history-author">
                  <MemberName id={kind === "member" ? sender : undefined} distinguish>{name || sourceLabels[source]}</MemberName>
                  {message.subarea_id && <small>{tasks?.get(message.subarea_id)?.title ?? "子区"}</small>}
                  <time dateTime={message.created_at}>{timestamp.format(new Date(message.created_at))}</time>
                  <span className="history-jump">跳转</span>
                </span>
                <span className="history-excerpt"><Excerpt content={message.content} search={search ?? ""} /></span>
              </span>
            </button>;
          })}
        </> : <div className="history-empty">
          <Icon name="search" size={36} />
          <p role={embedded ? undefined : "status"}>没有匹配消息。</p>
        </div>}
        {page && (before || data.next_cursor) && <div className="button-row">
          {before && <button onClick={() => show({ ...page, cursors: page.cursors.slice(0, -1) })}>上一页</button>}
          {data.next_cursor && <button onClick={() => show({ ...page, cursors: [...page.cursors, data.next_cursor] })}>下一页</button>}
        </div>}
      </>}
    </div>
  </div>;
}
