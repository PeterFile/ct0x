import { useEffect, useState } from "react";
import { query, readLocal, writeLocal } from "./client";
import { eventsPath } from "./types";
import type { EventType, Scope, WorkspaceEvent } from "./types";

const eventTypes: readonly EventType[] = [
  "project", "channel", "message", "delivery", "member", "policy", "grant", "thread",
  "session", "turn", "task", "decision", "artifact", "workspace_operation", "skill",
  "experience", "agent_profile", "provider", "reset",
];
const cursorKey = "aw:v1:event-cursor";
const batchLimit = 128;

export type Changes = { revision: number; reset: number; events: ReadonlyMap<string, { event: WorkspaceEvent; revision: number }> };
export const eventKey = (type: EventType, scope?: Partial<Scope>) => JSON.stringify([type, scope?.project_id ?? "", scope?.channel_id ?? ""]);

export function useEvents() {
  const [changes, setChanges] = useState<Changes>({ revision: 0, reset: 0, events: new Map() });
  const [status, setStatus] = useState<"connecting" | "live" | "offline">("connecting");
  useEffect(() => {
    if (typeof EventSource === "undefined") return;
    let source: EventSource;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let flushTimer: ReturnType<typeof setTimeout> | undefined;
    let cursor = readLocal(cursorKey, "");
    let delay = 500;
    let events = new Map<string, WorkspaceEvent>();
    let reset = false;
    function flush() {
      flushTimer = undefined;
      const batch = events;
      const invalidated = reset;
      try { writeLocal(cursorKey, cursor); } catch {}
      events = new Map();
      reset = false;
      setChanges(previous => {
        const revision = previous.revision + 1;
        const merged = invalidated ? new Map<string, { event: WorkspaceEvent; revision: number }>() : new Map(previous.events);
        for (const [key, event] of batch) {
          merged.delete(key);
          merged.set(key, { event, revision });
        }
        while (merged.size > batchLimit * 4) {
          const first = merged.keys().next().value;
          if (first !== undefined) merged.delete(first);
        }
        return { revision, reset: invalidated ? revision : previous.reset, events: merged };
      });
    }
    function receive(frame: MessageEvent<string>) {
      let event: WorkspaceEvent;
      try {
        event = JSON.parse(frame.data) as WorkspaceEvent;
      } catch {
        return;
      }
      if (!event || !eventTypes.includes(event.type)) return;
      const id = frame.lastEventId || event.id;
      if (event.type !== "reset" && id && id === cursor) return;
      if (id || event.type === "reset") cursor = id || "";
      if (event.type === "reset" || events.size >= batchLimit) {
        reset = true;
        events.clear();
      } else {
        events.set(eventKey(event.type, event), event);
        if (event.project_id || event.channel_id) events.set(eventKey(event.type), event);
        if (event.project_id && event.channel_id) events.set(eventKey(event.type, { project_id: event.project_id }), event);
      }
      flushTimer ??= setTimeout(flush, 40);
    }
    function connect() {
      source = new EventSource(query(eventsPath, { after: cursor }));
      source.onopen = () => {
        delay = 500;
        setStatus("live");
      };
      source.onmessage = receive;
      for (const type of eventTypes) source.addEventListener(type, receive as EventListener);
      source.onerror = () => {
        source.close();
        setStatus("offline");
        retry = setTimeout(connect, delay);
        delay = Math.min(delay * 2, 15_000);
      };
    }
    connect();
    return () => {
      source?.close();
      clearTimeout(retry);
      clearTimeout(flushTimer);
    };
  }, []);
  return { changes, status };
}
