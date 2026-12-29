import { memo, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, type ReactNode, type Ref } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Decision, Member, Message, Page, Task } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Input } from "../../ui/Input";
import { ScrollRail, type ScrollMark } from "../../ui/ScrollRail";
import { CursorPagination } from "../../ui/Pagination";
import { questionPreview } from "../inbox/inboxData";
import { plainMessageExcerpt } from "./MessageContent";
import { usePanelEntrance } from "../../ui/usePanelEntrance";
import "./history-search.css";

const sourceLabels: Record<Message["source_kind"], string> = {
  local_user_chat: "你", local_user_policy: "你", member: "成员", platform: "平台", unknown: "来源未知",
};
const timestamp = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "short" });
const searchDebounceMs = 200;
const maxFullMatches = 12;
const maxTermMatches = 6;
const maxSearchTerms = 16;
const maxSubsequenceGap = 6;
const maxSubsequenceHaystack = 16384;
const excerptLead = 80;
const excerptWindow = 240;

type HighlightRange = [number, number];
type CodePoint = { char: string; start: number; end: number };

function isSurrogateSplit(text: string, index: number) {
  if (index <= 0 || index >= text.length) return false;
  const code = text.charCodeAt(index);
  const prev = text.charCodeAt(index - 1);
  return code >= 0xdc00 && code <= 0xdfff && prev >= 0xd800 && prev <= 0xdbff;
}

function clampStart(text: string, index: number) {
  return isSurrogateSplit(text, index) ? index - 1 : index;
}

function clampEnd(text: string, index: number) {
  return isSurrogateSplit(text, index) ? index + 1 : index;
}

function collectSubstringRanges(lower: string, needle: string, limit: number, out: HighlightRange[]) {
  let count = 0;
  let from = 0;
  while (count < limit) {
    const index = lower.indexOf(needle, from);
    if (index < 0) break;
    out.push([index, index + needle.length]);
    from = index + needle.length;
    count += 1;
  }
  return count;
}

function toCodePoints(text: string): CodePoint[] {
  const points: CodePoint[] = [];
  let offset = 0;
  for (const char of text) {
    const end = offset + char.length;
    points.push({ char, start: offset, end });
    offset = end;
  }
  return points;
}

function findTightSubsequence(haystack: CodePoint[], needle: string[]): CodePoint[] | undefined {
  if (!needle.length || needle.length > haystack.length) return undefined;
  const maxSpan = needle.length * 4;
  let best: number[] | undefined;
  let bestSpan = Infinity;
  for (let start = 0; start <= haystack.length - needle.length; start += 1) {
    if (haystack[start].char !== needle[0]) continue;
    const positions = [start];
    let prev = start;
    let ok = true;
    for (let ni = 1; ni < needle.length; ni += 1) {
      const end = Math.min(haystack.length - 1, prev + 1 + maxSubsequenceGap);
      let found = -1;
      for (let pos = prev + 1; pos <= end; pos += 1) {
        if (haystack[pos].char === needle[ni]) {
          found = pos;
          break;
        }
      }
      if (found < 0) {
        ok = false;
        break;
      }
      positions.push(found);
      prev = found;
    }
    const span = prev - start + 1;
    if (ok && span <= maxSpan && span < bestSpan) {
      bestSpan = span;
      best = positions;
      if (span === needle.length) break;
    }
  }
  return best?.map(index => haystack[index]);
}

function findHighlightRanges(text: string, search: string): HighlightRange[] {
  const trimmed = search.trim();
  if (!trimmed || !text) return [];
  const lower = text.toLowerCase();
  if (lower.length !== text.length) return [];
  const normalized = trimmed.toLowerCase();
  const ranges: HighlightRange[] = [];
  if (collectSubstringRanges(lower, normalized, maxFullMatches, ranges) > 0) return ranges;
  let points: CodePoint[] | null | undefined;
  const seen = new Set<string>();
  for (const term of normalized.split(/\s+/).slice(0, maxSearchTerms)) {
    if (!term || seen.has(term)) continue;
    seen.add(term);
    if (collectSubstringRanges(lower, term, maxTermMatches, ranges) > 0) continue;
    const needle = Array.from(term);
    if (needle.length < 2 || needle.length > 32) continue;
    if (points === undefined) {
      const parsed = toCodePoints(lower);
      points = parsed.length > maxSubsequenceHaystack ? null : parsed;
    }
    if (!points) continue;
    const matched = findTightSubsequence(points, needle);
    if (!matched) continue;
    for (const point of matched) ranges.push([point.start, point.end]);
  }
  if (ranges.length <= 1) return ranges;
  ranges.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
  const merged: HighlightRange[] = [ranges[0]];
  for (let i = 1; i < ranges.length; i += 1) {
    const next = ranges[i];
    const prev = merged[merged.length - 1];
    if (next[0] <= prev[1]) {
      if (next[1] > prev[1]) prev[1] = next[1];
    } else {
      merged.push([next[0], next[1]]);
    }
  }
  return merged;
}

const Excerpt = memo(function Excerpt({ content, search }: { content: string; search: string }) {
  const text = plainMessageExcerpt(content);
  const ranges = findHighlightRanges(text, search);
  if (!ranges.length) {
    const end = clampEnd(text, excerptWindow);
    return end < text.length ? text.slice(0, end) + "…" : text;
  }
  const first = ranges[0];
  const windowStart = clampStart(text, Math.max(0, first[0] - excerptLead));
  const windowEnd = clampEnd(text, Math.min(text.length, Math.max(windowStart + excerptWindow, first[1])));
  const parts: ReactNode[] = [];
  let cursor = windowStart;
  for (const [rangeStart, rangeEnd] of ranges) {
    if (rangeEnd <= windowStart) continue;
    if (rangeStart >= windowEnd) break;
    const from = Math.max(rangeStart, windowStart);
    const to = Math.min(rangeEnd, windowEnd);
    if (from > cursor) parts.push(text.slice(cursor, from));
    parts.push(<mark key={from}>{text.slice(from, to)}</mark>);
    cursor = to;
  }
  if (cursor < windowEnd) parts.push(text.slice(cursor, windowEnd));
  return <>{windowStart > 0 && "…"}{parts}{windowEnd < text.length && "…"}</>;
});

function searchMarks(list: HTMLElement): ScrollMark[] {
  return Array.from(list.querySelectorAll<HTMLButtonElement>(".history-hit"), target => ({
    id: target.dataset.hit!, target,
    preview: () => target.querySelector(".history-excerpt")?.textContent ?? "",
    jump: () => target.click(),
  }));
}

type SearchPage = { search: string; cursors: string[] };
export type HistorySession = { input?: string; page?: SearchPage; scrollTop?: number; selected?: string; revealSelected?: boolean; ticket?: number };

export function HistorySearch({ path, revision, onJump, onLocate, tasks, members, decisions, channelName, inputRef, sessions, embedded, request, onClose }: {
  path: string; revision: number; onJump: (id: string) => void; members?: Member[]; channelName?: string;
  decisions?: Decision[];
  onLocate?: (message: Message) => void; tasks?: ReadonlyMap<string, Task>;
  inputRef?: Ref<HTMLInputElement>; sessions?: Map<string, HistorySession>;
  embedded?: boolean; request?: { term: string; ticket: number }; onClose?: () => void;
}) {
  const questions = useMemo(() => new Map(decisions?.map(item => [item.source_message_id, item])), [decisions]);
  const [initial] = useState(() => sessions?.get(path));
  const [initialRequest] = useState(() => request && request.ticket !== initial?.ticket ? request : undefined);
  const [input, setInput] = useState(() => initial?.input ?? "");
  const [page, setPage] = useState<SearchPage | undefined>(() => initialRequest ? { search: initialRequest.term, cursors: [] } : initial?.page);
  const [attempt, retry] = useReducer(n => n + 1, 0);
  const panel = useRef<HTMLDivElement>(null);
  usePanelEntrance(panel, true, "center");
  const results = useRef<HTMLDivElement>(null);
  const composing = useRef(false);
  const debounceRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const pageRef = useRef<SearchPage | undefined>(page);
  const handledTicket = useRef<number | undefined>(initialRequest?.ticket ?? initial?.ticket);
  const restored = !initialRequest && initial?.page === page ? initial : undefined;
  const search = page?.search;
  const before = page?.cursors.at(-1);
  const url = search === undefined ? "" : query(`${path}/history`, { q: search, fuzzy: search ? "1" : undefined, before, limit: 50 });
  const queryRevision = revision + attempt;
  const result = useQuery<Page<Message>>(url, queryRevision);
  const { data, error } = result;

  function cancelDebounce() {
    if (debounceRef.current !== undefined) {
      clearTimeout(debounceRef.current);
      debounceRef.current = undefined;
    }
  }

  function remember(values: HistorySession) {
    if (sessions) sessions.set(path, { ...sessions.get(path), ...values });
  }

  function show(next: SearchPage, ticket?: number) {
    remember({ page: next, scrollTop: 0, selected: undefined, revealSelected: false, ...(ticket === undefined ? {} : { ticket }) });
    setPage(next);
  }

  function clearPage(extra?: HistorySession) {
    remember({ ...extra, page: undefined, scrollTop: 0, selected: undefined, revealSelected: false, ticket: handledTicket.current });
    setPage(undefined);
  }

  function scheduleSearch(next: string) {
    cancelDebounce();
    const term = next.trim();
    if (!term) {
      clearPage();
      return;
    }
    debounceRef.current = setTimeout(() => {
      debounceRef.current = undefined;
      const current = pageRef.current;
      if (current?.search === term && !current.cursors.length) return;
      show({ search: term, cursors: [] });
    }, searchDebounceMs);
  }

  function clearInput() {
    cancelDebounce();
    setInput("");
    clearPage({ input: "" });
  }

  useLayoutEffect(() => {
    pageRef.current = page;
  }, [page]);

  useLayoutEffect(() => {
    composing.current = false;
    if (!embedded && sessions) setInput(sessions.get(path)?.input ?? "");
    return cancelDebounce;
  }, [embedded, path, sessions]);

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

  const term = embedded ? sessions?.get(path)?.input?.trim() : input.trim();
  const different = search !== undefined && term !== undefined && search !== term;
  const title = embedded ? channelName : channelName ? `搜索 #${channelName}` : "搜索历史";
  const queryLabel = different ? search || "最近消息" : "";
  const count = data?.items?.length ?? 0;
  const paged = Boolean(before || data?.next_cursor);
  const empty = paged ? "本页没有匹配消息" : "没有匹配消息";
  const summary = data ? count ? `${paged ? "本页 " : ""}${count} 条结果` : embedded ? empty : ""
    : search !== undefined && !error ? "正在搜索…" : "";
  const refreshing = "revision" in result && result.revision !== queryRevision;
  return <div ref={panel} className="history-search" data-embedded={embedded || undefined}
    onKeyDown={event => {
      if (!onClose || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || composing.current) return;
      event.preventDefault();
      event.stopPropagation();
      cancelDebounce();
      onClose();
    }}>
    <header className="history-header">
      <h2>{title || "搜索结果"}{queryLabel && <span tabIndex={0}> {queryLabel}</span>}</h2>
      {summary && <p role="status">{summary}</p>}
      {onClose && <Button type="button" variant="icon" aria-label={embedded ? "收起搜索结果" : "关闭搜索，保留输入"}
        onClick={onClose}><Icon name="close" size={16} /></Button>}
    </header>
    {!embedded && <form role="search" onSubmit={event => {
      event.preventDefault();
      if (composing.current) return;
      cancelDebounce();
      const term = input.trim();
      if (term === search && !before) retry();
      show({ search: term, cursors: [] });
    }}>
      <Input ref={inputRef} name="q" type="search" aria-label="搜索历史" placeholder="搜索频道消息" autoFocus
        value={input}
        onCompositionStart={() => {
          composing.current = true;
          cancelDebounce();
        }}
        onCompositionEnd={event => {
          composing.current = false;
          const next = event.currentTarget.value;
          setInput(next);
          remember({ input: next });
          scheduleSearch(next);
        }}
        onChange={event => {
          const next = event.currentTarget.value;
          setInput(next);
          remember({ input: next });
          cancelDebounce();
          if (!composing.current) scheduleSearch(next);
        }}
        trailing={input && <Button key="clear" type="button" variant="icon" aria-label="清除搜索" onClick={event => {
          event.currentTarget.form?.querySelector("input")?.focus();
          clearInput();
        }}><Icon name="close" size={16} /></Button>} />
      {!input && <Button key="submit" type="submit" variant="ghost" className="history-recent"><Icon name="search" size={14} />最近消息</Button>}
    </form>}
    <div ref={results} className="history-results ws-stack" role="region" aria-label="搜索结果"
      onScroll={event => { if (data) remember({ scrollTop: event.currentTarget.scrollTop, revealSelected: false }); }}>
      <ScrollRail key={search} mode="hit" marks={searchMarks} />
      {error && <AlertBanner size="sm" variant="danger"
        title={<>{data ? "结果未刷新，显示上次内容" : "搜索失败"}：{error}</>}
        action={{ label: refreshing ? "正在重试…" : "重试搜索", onClick: retry, disabled: refreshing }} />}
      {search === undefined && !embedded && <p className="history-empty">含子区，输入自动模糊匹配。空词按 Enter 查看最近消息。</p>}
      {data && <>
        {data.items?.length ? <>
          {data.items.map(message => {
            const { source_kind: source, sender_id: sender } = message;
            const kind = source === "member" ? "member" : source === "local_user_chat" || source === "local_user_policy" ? "user" : "system";
            const name = kind === "member" ? members?.find(member => member.id === sender)?.name : undefined;
            const preview = questionPreview(message, questions.get(message.id));
            const excerpt = preview && (!search || plainMessageExcerpt(preview).toLowerCase().includes(search.toLowerCase()))
              ? preview : message.content;
            return <button key={message.id} data-hit={message.id} className="history-hit" aria-current={restored?.selected === message.id || undefined}
              onClick={() => {
                remember({ selected: message.id, scrollTop: results.current?.scrollTop, revealSelected: true });
                if (onLocate) onLocate(message);
                else onJump(message.id);
              }}>
              <Avatar id={sender} size={28} kind={kind} />
              <span>
                <span className="history-author">
                  <MemberName id={kind === "member" ? sender : undefined} distinguish>{name || sourceLabels[source]}</MemberName>
                  <small>{message.subarea_id ? tasks?.get(message.subarea_id)?.title ?? "子区" : "主频道"}</small>
                  <time dateTime={message.created_at}>{timestamp.format(new Date(message.created_at))}</time>
                  <span className="history-jump"><span className="sr-only">跳转到原消息</span><Icon name="back" size={14} /></span>
                </span>
                <span className="history-excerpt"><Excerpt content={excerpt} search={search ?? ""} /></span>
              </span>
            </button>;
          })}
        </> : !embedded && <EmptyState compact variant="no-results" className="px-2" title={empty} />}
        {page && <CursorPagination aria-label="搜索结果分页"
          previous={before ? { onClick: () => show({ ...page, cursors: page.cursors.slice(0, -1) }) } : undefined}
          next={data.next_cursor ? { onClick: () => show({ ...page, cursors: [...page.cursors, data.next_cursor] }) } : undefined} />}
      </>}
    </div>
  </div>;
}
