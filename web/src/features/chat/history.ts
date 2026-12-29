import { t } from "../../i18n/chat";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import type { PointerEvent, RefObject } from "react";
import { scrollRevealMs } from "../../ui/scrollThumb";
import { ApiError, channelPath, errorText, query, readLocal, request, streamKey, writeLocal } from "../../api/client";
import { directChatsPath, directPath, inDirectChat } from "../../api/directChats";
import { subscribeMessageUpdates } from "../../api/events";
import { useRefresh } from "../../api/queries";
import type { BranchSource, HistoryQuery, Message, Page } from "../../api/types";

const limit = 50;

export function messageLookup(path: string) {
  return path + (path.startsWith(directChatsPath) ? "/messages" : "/history");
}

export function inChat(message: Message, path: string) {
  return path.startsWith(directChatsPath) ? inDirectChat(message, path) : !message.direct_chat_id && channelPath(message) === path;
}

export type MessageJump = { id: string; ticket: number; focusNotice?: boolean; source?: BranchSource; verified?: Message };

export function sourcePath(source: BranchSource) {
  return source.direct_chat_id === undefined ? channelPath(source) : directPath(source.direct_chat_id);
}

export async function readSourceMessage(source: BranchSource, project: string | undefined, signal: AbortSignal) {
  const path = sourcePath(source);
  const page = await history(messageLookup(path), { message_id: source.message_id, subarea_id: source.subarea_id }, signal);
  const message = page.items?.[0];
  if (page.items?.length !== 1 || page.next_cursor || !message || message.id !== source.message_id ||
      !inChat(message, path) || message.subarea_id !== source.subarea_id || (message.project_id ?? "") !== (project ?? "") ||
      !Number.isSafeInteger(message.sequence) || message.sequence <= 0) {
    throw new ApiError(404, { code: "not_found", message: t("原消息已不可用。") });
  }
  return message;
}

export async function history(path: string, values: HistoryQuery, signal?: AbortSignal) {
  const page = await request<Page<Message>>(query(path, { limit, ...values }), { signal });
  if (path.startsWith(directChatsPath) && page.items?.some(item => !inDirectChat(item, path.slice(0, -"/messages".length)))) {
    throw new ApiError(0, { code: "unavailable", message: t("收到的消息与当前私聊不符。") });
  }
  return page;
}

function merge(first: Message[], second: Message[]) {
  return [...new Map([...first, ...second].map(message => [message.id, message])).values()].sort((a, b) => a.sequence - b.sequence);
}

type Gap = { end: number; before: string; after_sequence?: number };

function olderGap(page: Page<Message>): Gap[] {
  const end = page.items?.at(-1)?.sequence;
  return end && page.next_cursor ? [{ end, before: page.next_cursor }] : [];
}

function newerGap(gap: Gap, page: Page<Message>): Gap[] {
  const after_sequence = page.items?.at(-1)?.sequence;
  return after_sequence && page.next_cursor ? [{ ...gap, after_sequence }] : [];
}

export function useFeed(path: string, messageRevision: number, live: boolean, subarea_id?: string, sourceProject?: string, reset = 0) {
  const [feed, setFeed] = useState<{ items: Message[]; ready: boolean }>({ items: [], ready: false });
  const [gaps, setGaps] = useState<Gap[]>([]);
  const [failure, setFailure] = useState("");
  const [reload, setReload] = useState(0);
  const [retrying, setRetrying] = useState(false);
  const [gapFailures, setGapFailures] = useState(() => new Map<Gap, string>());
  const [paging, setPaging] = useState<Gap>();
  const latest = useRef(0);
  const unsettled = useRef(new Set<string>());
  const routed = useRef(new Set<string>());
  const changed = useRef(new Set<string>());
  const lastReset = useRef(reset);
  useEffect(() => subscribeMessageUpdates((channel, id) => {
    if (channel === path) changed.current.add(id);
  }), [path]);
  const ready = useRef(false);
  const alive = useRef(false);
  const add = useCallback((items: Message[]) => {
    if (!alive.current) return;
    items = items.filter(item => item.subarea_id === subarea_id && inChat(item, path) &&
      (sourceProject === undefined || (item.project_id ?? "") === sourceProject));
    if (!items.length) return;
    for (const item of items) {
      if (item.route) routed.current.add(item.id);
      if (item.route?.work_input_state === "queued" || item.route?.work_input_state === "received" || item.route?.status === "pending" || item.route?.queue_state === "queued" ||
          item.route?.queue_state === "processing" || item.route?.queue_state === "awaiting_reconciliation" ||
          item.route?.steer_state === "pending" || item.route?.steer_state === "sending" || item.route?.steer_state === "unknown") unsettled.current.add(item.id);
      else unsettled.current.delete(item.id);
    }
    setFeed(previous => ({ ...previous, items: merge(previous.items, items) }));
  }, [subarea_id, sourceProject, path]);

  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);
  const target = useMemo(() => ({ messageRevision, reset, live, reload }), [messageRevision, reset, live, reload]);
  const refresh = useCallback(async ({ reset }: typeof target, signal: AbortSignal) => {
    if (reset !== lastReset.current) {
      for (const id of routed.current) changed.current.add(id);
      lastReset.current = reset;
    }
    for (const id of changed.current) {
      if (routed.current.has(id)) unsettled.current.add(id);
    }
    changed.current.clear();
    const ids = [...unsettled.current];
    try {
      if (!ready.current) {
        const page = await history(`${path}/messages`, { subarea_id }, signal);
        if (signal.aborted) return;
        ready.current = true;
        for (const item of page.items ?? []) latest.current = Math.max(latest.current, item.sequence);
        setFeed(previous => ({ ...previous, ready: true }));
        setGaps(olderGap(page));
        add(page.items ?? []);
      } else {
        const wasEmpty = latest.current === 0;
        let before = "";
        let highWater = latest.current;
        do {
          const page = await history(`${path}/messages`, { subarea_id, after_sequence: wasEmpty ? undefined : latest.current, before }, signal);
          if (signal.aborted) return;
          for (const item of page.items ?? []) highWater = Math.max(highWater, item.sequence);
          add(page.items ?? []);
          if (!page.next_cursor) break;
          if (wasEmpty) {
            if (before === page.next_cursor) break;
            before = page.next_cursor;
          } else {
            if (highWater <= latest.current) break;
            latest.current = highWater;
          }
        } while (true);
        latest.current = highWater;
      }
      let failed: PromiseRejectedResult | undefined;
      for (let i = 0; i < ids.length && !signal.aborted; i += 8) {
        const group = ids.slice(i, i + 8);
        const pages = await Promise.allSettled(group.map(message_id => history(messageLookup(path), { message_id }, signal)));
        if (signal.aborted) return;
        failed ??= pages.find(page => page.status === "rejected");
        add(pages.flatMap((page, index) => page.status === "fulfilled"
          ? page.value.items?.filter(message => message.id === group[index]) ?? []
          : []));
      }
      if (failed) throw failed.reason;
      setFailure("");
    } catch (error) {
      if (!signal.aborted) setFailure(errorText(error));
      throw error;
    } finally {
      if (!signal.aborted) setRetrying(false);
    }
  }, [path, add, subarea_id]);
  useRefresh(target, refresh);

  const loadAround = useCallback(async (source: Message, signal: AbortSignal) => {
    const gap = gaps.find(item => (item.after_sequence ?? 0) < source.sequence && source.sequence < item.end);
    if (!gap) return add([source]);
    const neighbors = limit / 2;
    const [older, newer] = await Promise.all([
      history(`${path}/messages`, { subarea_id, before: String(source.sequence), limit: neighbors + 1 }, signal),
      history(`${path}/messages`, { subarea_id, after_sequence: source.sequence, before: gap.before, limit: neighbors }, signal),
    ]);
    if (signal.aborted) return;
    const previous = older.items?.filter(item => item.sequence > (gap.after_sequence ?? 0)) ?? [];
    const remaining = newerGap(gap, newer);
    if (previous.length > neighbors) {
      const end = previous[neighbors - 1].sequence;
      remaining.push({ end, before: String(end), after_sequence: gap.after_sequence });
    }
    setGaps(current => current.flatMap(item => item === gap ? remaining : item));
    add([...previous.slice(0, neighbors), source, ...newer.items ?? []]);
  }, [add, gaps, path, subarea_id]);

  async function loadPage(gap: Gap) {
    if (paging) return;
    setPaging(gap);
    try {
      const page = await history(`${path}/messages`, { subarea_id, before: gap.before, after_sequence: gap.after_sequence });
      if (!alive.current) return;
      const remaining = gap.after_sequence ? newerGap(gap, page) : page.next_cursor === gap.before ? [] : olderGap(page);
      setGaps(current => current.flatMap(item => item === gap ? remaining : item));
      add(page.items ?? []);
      setGapFailures(current => {
        if (!current.has(gap)) return current;
        const next = new Map(current);
        next.delete(gap);
        return next;
      });
    } catch (error) {
      if (alive.current) setGapFailures(current => new Map(current).set(gap, errorText(error)));
    } finally {
      if (alive.current) setPaging(undefined);
    }
  }

  return {
    ...feed, sourceProject, failure, retrying, retry: () => { setRetrying(true); setReload(n => n + 1); }, paging, gapFailures,
    gaps: new Map(gaps.map(gap => [gap.end, gap])), add, loadPage, loadAround,
  };
}

type MessageAnchor = { message: string; offset: number };
type Position = "latest" | MessageAnchor | { turn: string; part?: string; offset: number };

function rows(list: HTMLElement) {
  return list.querySelectorAll<HTMLElement>("[data-message], [data-turn]");
}

function readingTop(list: HTMLElement) {
  return list.getBoundingClientRect().top + (Number.parseFloat(getComputedStyle(list).paddingTop) || 0);
}

export function captureReadingPosition(path: string) {
  const key = `aw:v1:position:${path}`;
  const position = readLocal<MessageAnchor | "latest">(key, "latest");
  return () => writeLocal(key, position);
}

function subscribeAttention(change: () => void) {
  document.addEventListener("visibilitychange", change);
  document.addEventListener("focusin", change);
  document.addEventListener("close", change, true);
  window.addEventListener("focus", change);
  window.addEventListener("blur", change);
  return () => {
    document.removeEventListener("visibilitychange", change);
    document.removeEventListener("focusin", change);
    document.removeEventListener("close", change, true);
    window.removeEventListener("focus", change);
    window.removeEventListener("blur", change);
  };
}

function foreground() {
  return !document.hidden && document.hasFocus() && !document.querySelector("dialog[open], dialog[data-suspended]");
}

export function useTimeline(path: string, visible: boolean, feed: ReturnType<typeof useFeed>, jump?: MessageJump,
  subareaId?: string, onLocate?: (message: Message) => void, layoutSignal?: string, firstUnread?: string) {
  const { ready, items, loadAround, sourceProject } = feed;
  const location = streamKey(path, subareaId);
  const key = `aw:v1:position:${location}`;
  const [saved] = useState(() => readLocal<MessageAnchor | "latest">(key, "latest"));
  const position = useRef<Position>(saved);
  const restoredTop = useRef<number | null>(null);
  const settledTop = useRef<number | null>(null);
  const restoredWidth = useRef(0);
  const restoredHeight = useRef(0);
  const restoredScrollHeight = useRef(0);
  const list = useRef<HTMLDivElement>(null);
  const stream = useRef<HTMLDivElement>(null);
  const [following, setFollowing] = useState(saved === "latest");
  const readKey = `aw:v1:read:${location}`;
  const [readThrough, setReadThrough] = useState(() => readLocal(readKey, 0));
  const last = items.at(-1)?.sequence ?? 0;
  const unread = !following && readThrough ? items.find(item => item.sequence > readThrough)?.id : undefined;
  const [located, setLocated] = useState("");
  useEffect(() => {
    if (!located) return;
    function dismiss(event: MouseEvent) {
      const row = event.target instanceof Element && event.target.closest<HTMLElement>("[data-message]");
      if (!row || row.dataset.message !== located || !list.current?.contains(row)) setLocated("");
    }
    document.addEventListener("click", dismiss, true);
    return () => document.removeEventListener("click", dismiss, true);
  }, [located]);
  const [failure, setFailure] = useState<{ id: string; reason: string }>();
  const [target, setTarget] = useState<MessageAnchor | null>(saved !== "latest" ? saved : firstUnread ? { message: firstUnread, offset: 0 } : null);
  const [handled, setHandled] = useState(0);
  const active = useSyncExternalStore(subscribeAttention, foreground);
  const showingSource = jump?.source && (jump.id === located || jump.id === failure?.id);
  const attentive = visible && active && ready && !target && !showingSource && (!jump || jump.ticket === handled);
  const reading = attentive && following;
  useEffect(() => {
    if (reading && last > readThrough) {
      writeLocal(readKey, last);
      setReadThrough(last);
    }
  }, [readKey, reading, last, readThrough]);

  const remember = useCallback((anchor: Position) => {
    position.current = anchor;
    setFollowing(anchor === "latest");
    if (!showingSource) writeLocal(key, anchor !== "latest" && "turn" in anchor ? "latest" : anchor);
  }, [key, showingSource]);

  function capturePosition(node: HTMLDivElement) {
    if (node.scrollHeight - node.scrollTop - node.clientHeight <= 1) {
      remember("latest");
      return;
    }
    const top = readingTop(node);
    for (const row of rows(node)) {
      const rect = row.getBoundingClientRect();
      if (rect.bottom <= top) continue;
      const { message, turn, part } = row.dataset;
      const offset = rect.top - top;
      if (message) remember({ message, offset });
      else if (turn) remember({ turn, part, offset });
      return;
    }
  }

  function hasPendingUserScroll(node: HTMLDivElement) {
    if (settledTop.current === null || Math.abs(node.scrollTop - settledTop.current) <= 1) return false;
    const clampedToBottom = node.scrollTop < settledTop.current && node.scrollHeight - node.scrollTop - node.clientHeight <= 1;
    return !clampedToBottom;
  }

  function rememberScroll(): boolean {
    const node = list.current;
    if (!node || !visible || !ready) return false;
    const resized = (restoredWidth.current && node.clientWidth !== restoredWidth.current) ||
      (restoredHeight.current && node.clientHeight !== restoredHeight.current);
    if (resized && !hasPendingUserScroll(node)) {
      restore();
      return false;
    }
    const restored = !resized && restoredTop.current !== null && Math.abs(node.scrollTop - restoredTop.current) <= 0.5;
    restoredTop.current = null;
    if (restored) {
      settledTop.current = node.scrollTop;
      restoredWidth.current = node.clientWidth;
      restoredHeight.current = node.clientHeight;
      restoredScrollHeight.current = node.scrollHeight;
      return false;
    }
    const scrollHeightShrank = restoredScrollHeight.current > 0 && node.scrollHeight < restoredScrollHeight.current;
    settledTop.current = node.scrollTop;
    restoredWidth.current = node.clientWidth;
    restoredHeight.current = node.clientHeight;
    restoredScrollHeight.current = node.scrollHeight;
    const scrollable = node.scrollHeight > node.clientHeight;
    capturePosition(node);
    if (position.current === "latest") {
      if (resized) restore();
      return scrollable && !scrollHeightShrank;
    }
    return scrollable;
  }

  const locate = useCallback((id: string) => {
    setLocated(id);
    setFailure(undefined);
    setTarget({ message: id, offset: 0 });
  }, []);

  useEffect(() => {
    if (jump && jump.ticket !== handled) {
      setHandled(jump.ticket);
      locate(jump.id);
    }
  }, [jump, handled]);

  const missing = ready && target && !items.some(item => item.id === target.message) ? target.message : "";
  const origin = missing && jump?.id === missing && jump.source ? jump : undefined;
  useEffect(() => {
    if (!missing) return;
    const controller = new AbortController();
    const lookup = origin?.source
      ? origin.verified && origin.verified.project_id === sourceProject
        ? Promise.resolve(origin.verified) : readSourceMessage(origin.source, sourceProject, controller.signal)
      : history(messageLookup(path), { message_id: missing }, controller.signal)
        .then(page => page.items?.find(item => item.id === missing && inChat(item, path)));
    void lookup.then(source => {
      if (controller.signal.aborted) return;
      if (source && source.subarea_id !== subareaId && onLocate && !origin) {
        setLocated("");
        setTarget(null);
        onLocate(source);
        return;
      }
      if (source && source.subarea_id === subareaId) {
        return loadAround(source, controller.signal);
      }
      setLocated("");
      setFailure({ id: missing, reason: t("无法定位该消息。") });
      setTarget(null);
    }).catch(error => {
      if (controller.signal.aborted) return;
      setLocated("");
      setFailure({ id: missing, reason: t("原消息读取失败：") + errorText(error) });
      setTarget(null);
    });
    return () => controller.abort();
  }, [path, missing, loadAround, subareaId, onLocate, origin, sourceProject]);

  function restore() {
    const node = list.current;
    if (!node) return;
    restoredWidth.current = node.clientWidth;
    restoredHeight.current = node.clientHeight;
    restoredScrollHeight.current = node.scrollHeight;
    const anchor = position.current;
    if (anchor === "latest") {
      node.scrollTop = node.scrollHeight;
      restoredTop.current = node.scrollTop;
      settledTop.current = node.scrollTop;
      return;
    }
    for (const row of rows(node)) {
      if ("message" in anchor ? row.dataset.message !== anchor.message :
        row.dataset.turn !== anchor.turn || row.dataset.part !== anchor.part) continue;
      node.scrollTop += row.getBoundingClientRect().top - readingTop(node) - anchor.offset;
      restoredTop.current = node.scrollTop;
      settledTop.current = node.scrollTop;
      if (node.clientHeight > 0 && node.scrollHeight - node.clientHeight - node.scrollTop <= 1) remember("latest");
      return;
    }
  }

  useLayoutEffect(() => {
    if (!visible || !ready) return;
    if (target && !missing) remember(target);
    restore();
    if (!target || missing) return;
    if (jump?.source && target.message === jump.id && list.current &&
        !document.activeElement?.matches("textarea, input, [contenteditable=true]")) {
      const row = Array.from(rows(list.current)).find(item => item.dataset.message === jump.id);
      row?.focus({ preventScroll: true });
    }
    setTarget(null);
  }, [visible, ready, items, target, missing, remember, layoutSignal, jump]);

  useLayoutEffect(() => {
    if (!visible || !ready || !list.current || !stream.current || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      const node = list.current;
      if (node && hasPendingUserScroll(node)) {
        capturePosition(node);
        settledTop.current = node.scrollTop;
        restoredWidth.current = node.clientWidth;
        restoredHeight.current = node.clientHeight;
        restoredScrollHeight.current = node.scrollHeight;
        if (position.current === "latest") restore();
        return;
      }
      restore();
    });
    observer.observe(list.current);
    observer.observe(stream.current);
    return () => observer.disconnect();
  }, [visible, ready]);

  function latest() {
    setTarget(null);
    setLocated("");
    setFailure(undefined);
    remember("latest");
    restore();
  }

  return { list, stream, rememberScroll, locate, located, following, reading, attentive, latest, failure, unread };
}

export function useScrollReveal(
  list: RefObject<HTMLDivElement | null>,
  visible: boolean,
  resetKey: string,
  onScroll: () => boolean,
) {
  const timer = useRef<number | null>(null);
  const pointerDown = useRef(false);

  const clearTimer = useCallback(() => {
    if (timer.current !== null) {
      window.clearTimeout(timer.current);
      timer.current = null;
    }
  }, []);

  const scheduleHide = useCallback(() => {
    clearTimer();
    timer.current = window.setTimeout(() => {
      timer.current = null;
      if (!pointerDown.current) list.current?.removeAttribute("data-scrolling");
    }, scrollRevealMs);
  }, [clearTimer, list]);

  const releasePointer = useCallback(function release() {
    if (!pointerDown.current) return;
    pointerDown.current = false;
    window.removeEventListener("pointerup", release);
    window.removeEventListener("pointercancel", release);
    window.removeEventListener("blur", release);
    if (list.current?.dataset.scrolling === "true") scheduleHide();
  }, [list, scheduleHide]);

  const reset = useCallback(() => {
    pointerDown.current = false;
    window.removeEventListener("pointerup", releasePointer);
    window.removeEventListener("pointercancel", releasePointer);
    window.removeEventListener("blur", releasePointer);
    clearTimer();
    list.current?.removeAttribute("data-scrolling");
  }, [clearTimer, list, releasePointer]);

  useEffect(() => {
    if (!visible) reset();
    return reset;
  }, [visible, resetKey, reset]);

  function handleScroll() {
    if (!onScroll()) return;
    const node = list.current;
    if (!node) return;
    node.dataset.scrolling = "true";
    clearTimer();
    if (!pointerDown.current) scheduleHide();
  }

  function handlePointerDown(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0) return;
    pointerDown.current = true;
    if (list.current?.dataset.scrolling === "true") clearTimer();
    window.addEventListener("pointerup", releasePointer);
    window.addEventListener("pointercancel", releasePointer);
    window.addEventListener("blur", releasePointer);
  }

  return { onScroll: handleScroll, onPointerDown: handlePointerDown };
}
