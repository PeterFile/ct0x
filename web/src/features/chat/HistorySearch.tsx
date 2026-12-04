import { useState } from "react";
import { query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Message, Page, Thread } from "../../api/types";
import { plainMessageExcerpt } from "./MessageContent";

export function HistorySearch({ path, revision, threads, onJump }: {
  path: string; revision: number; threads: Thread[]; onJump: (id: string) => void;
}) {
  const [search, setSearch] = useState({ q: "", thread_id: "" });
  const [submitted, setSubmitted] = useState(false);
  const [before, setBefore] = useState("");
  const [previous, setPrevious] = useState<string[]>([]);
  const { data, error } = useQuery<Page<Message>>(submitted ? query(`${path}/history`, { ...search, before, limit: 50 }) : "", revision);
  return <>
    <form className="ws-form" onSubmit={event => {
      event.preventDefault();
      const fields = new FormData(event.currentTarget);
      setSearch({ q: String(fields.get("q") ?? "").trim(), thread_id: String(fields.get("thread") ?? "") });
      setPrevious([]);
      setBefore("");
      setSubmitted(true);
    }}>
      <label>搜索历史<input name="q" type="search" autoFocus /></label>
      <label>话题<select name="thread"><option value="">全部话题</option>{threads.map(thread => <option key={thread.id} value={thread.id}>{thread.title}</option>)}</select></label>
      <button>搜索</button>
    </form>
    {error && <p role="alert">{error}</p>}
    {data && <div className="ws-stack">
      {(data.items ?? []).map(message => <button key={message.id} className="history-hit" onClick={() => onJump(message.id)}><time>{new Date(message.created_at).toLocaleString("zh-CN")}</time><span>{plainMessageExcerpt(message.content)}</span></button>)}
      {!data.items?.length && <p className="muted">没有匹配消息。</p>}
      <div className="button-row">
        {!!previous.length && <button onClick={() => { setBefore(previous.at(-1) ?? ""); setPrevious(previous.slice(0, -1)); }}>上一页</button>}
        {data.next_cursor && <button onClick={() => { setPrevious([...previous, before]); setBefore(data.next_cursor); }}>下一页</button>}
      </div>
    </div>}
  </>;
}
