import { useCallback, useEffect, useRef, useState } from "react";
import { errorText, query, request } from "../../api/client";
import type { HistoryQuery, Message, Page } from "../../api/types";

const limit = 50;

export function history(path: string, values: HistoryQuery, signal?: AbortSignal) {
  return request<Page<Message>>(query(path, { limit, ...values }), { signal });
}

function merge(first: Message[], second: Message[]) {
  return [...new Map([...first, ...second].map(message => [message.id, message])).values()].sort((a, b) => a.sequence - b.sequence);
}

export function useFeed(path: string, messageRevision: number, threadRevision: number, correctionId?: string) {
  const [feed, setFeed] = useState<{ items: Message[]; cursor: string; ready: boolean }>({ items: [], cursor: "", ready: false });
  const [failure, setFailure] = useState("");
  const [paging, setPaging] = useState(false);
  const latest = useRef(0);
  const ready = useRef(false);
  const alive = useRef(false);
  const add = useCallback((items: Message[]) => {
    if (!alive.current) return;
    setFeed(previous => ({ ...previous, items: merge(previous.items, items) }));
  }, []);

  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    async function refresh() {
      try {
        if (!ready.current) {
          const page = await history(`${path}/messages`, {}, controller.signal);
          if (controller.signal.aborted) return;
          ready.current = true;
          for (const item of page.items ?? []) latest.current = Math.max(latest.current, item.sequence);
          setFeed(previous => ({ ...previous, ready: true, cursor: page.next_cursor }));
          add(page.items ?? []);
        } else {
          const wasEmpty = latest.current === 0;
          let before = "";
          let highWater = latest.current;
          do {
            const page = await history(`${path}/messages`, { after_sequence: wasEmpty ? undefined : latest.current, before }, controller.signal);
            if (controller.signal.aborted) return;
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
        setFailure("");
      } catch (error) {
        if (!controller.signal.aborted) setFailure(errorText(error));
      }
    }
    void refresh();
    return () => controller.abort();
  }, [path, messageRevision, add]);

  useEffect(() => {
    if (!threadRevision) return;
    const controller = new AbortController();
    history(`${path}/history`, { message_id: correctionId }, controller.signal).then(page => {
      if (!controller.signal.aborted) add(page.items ?? []);
    }, error => { if (!controller.signal.aborted) setFailure(errorText(error)); });
    return () => controller.abort();
  }, [path, threadRevision, correctionId, add]);

  async function loadOlder() {
    if (!feed.cursor || paging) return;
    setPaging(true);
    try {
      const page = await history(`${path}/messages`, { before: feed.cursor });
      if (!alive.current) return;
      setFeed(previous => ({ ...previous, cursor: page.next_cursor === previous.cursor ? "" : page.next_cursor }));
      add(page.items ?? []);
      setFailure("");
    } catch (error) {
      if (alive.current) setFailure(errorText(error));
    } finally {
      if (alive.current) setPaging(false);
    }
  }

  return { ...feed, failure, paging, add, loadOlder };
}
