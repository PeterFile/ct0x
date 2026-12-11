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

export function useFeed(path: string, messageRevision: number, live: boolean) {
  const [feed, setFeed] = useState<{ items: Message[]; cursor: string; ready: boolean }>({ items: [], cursor: "", ready: false });
  const [failure, setFailure] = useState("");
  const [paging, setPaging] = useState(false);
  const latest = useRef(0);
  const unsettled = useRef(new Set<string>());
  const ready = useRef(false);
  const alive = useRef(false);
  const add = useCallback((items: Message[]) => {
    if (!alive.current) return;
    for (const item of items) {
      if (item.route?.status === "pending" || item.route?.queue_state === "queued" ||
          item.route?.queue_state === "processing" || item.route?.queue_state === "awaiting_reconciliation" ||
          item.route?.steer_state === "pending" || item.route?.steer_state === "sending" || item.route?.steer_state === "unknown") unsettled.current.add(item.id);
      else unsettled.current.delete(item.id);
    }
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
    async function refreshUnsettled() {
      const ids = [...unsettled.current];
      for (let i = 0; i < ids.length && !controller.signal.aborted; i += 8) {
        const group = ids.slice(i, i + 8);
        const pages = await Promise.allSettled(group.map(message_id => history(`${path}/history`, { message_id }, controller.signal)));
        if (controller.signal.aborted) return;
        const messages = pages.flatMap((result, index) => result.status === "fulfilled"
          ? result.value.items?.filter(message => message.id === group[index]) ?? []
          : []);
        if (messages.length) add(messages);
      }
    }
    void refreshUnsettled();
    void refresh();
    return () => controller.abort();
  }, [path, messageRevision, live, add]);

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
