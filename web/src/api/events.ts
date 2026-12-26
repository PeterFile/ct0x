import { useEffect, useState } from "react";
import { channelPath, query, readLocal, writeLocal } from "./client";
import { applyLiveActivity } from "./liveActivity";
import { eventsPath } from "./types";
import type { LiveRunActivity } from "./liveActivity";
import type { EventType, Scope, WorkspaceEvent } from "./types";

const eventTypes: readonly EventType[] = [
  "project", "channel", "direct_chat", "message", "delivery", "member", "policy",
  "session", "turn", "task", "decision", "inbox", "skill",
  "experience", "agent_profile", "bot", "provider", "terminal", "reset",
];
const cursorKey = "aw:v1:event-cursor";
const batchLimit = 128;
const emptyActivity: ReadonlyMap<string, LiveRunActivity> = new Map();

export type Changes = { revision: number; reset: number; events: ReadonlyMap<string, { event: WorkspaceEvent; revision: number }> };
export const eventKey = (type: EventType, scope?: Partial<Scope> & { entity_id?: string }) =>
  type === "direct_chat" ? JSON.stringify([type, scope?.entity_id ?? ""]) : JSON.stringify([type, scope?.project_id ?? "", scope?.channel_id ?? ""]);

const messageListeners = new Set<(path: string, id: string) => void>();

export function subscribeMessageUpdates(update: (path: string, id: string) => void) {
  messageListeners.add(update);
  return () => { messageListeners.delete(update); };
}

export function markMessageUpdated(path: string, id: string) {
  for (const update of messageListeners) update(path, id);
}

export function useEvents(activityScope?: Scope & { subarea_id?: string }) {
  const project = activityScope?.project_id ?? "";
  const channel = activityScope?.channel_id ?? "";
  const area = activityScope?.subarea_id;
  const selection = JSON.stringify([project, channel, area]);
  const [changes, setChanges] = useState<Changes>({ revision: 0, reset: 0, events: new Map() });
  const [status, setStatus] = useState<"connecting" | "live" | "offline">("connecting");
  const [activity, setActivity] = useState({ selection, runs: emptyActivity, prior: emptyActivity, fresh: false });
  const [durable] = useState(() => ({
    cursor: readLocal(cursorKey, ""),
    events: new Map<string, WorkspaceEvent>(),
    reset: false,
    timer: undefined as ReturnType<typeof setTimeout> | undefined,
  }));

  useEffect(() => () => {
    clearTimeout(durable.timer);
    durable.timer = undefined;
  }, [durable]);

  useEffect(() => {
    if (typeof EventSource === "undefined") return;
    let source: EventSource;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let disposed = false;
    let delay = 500;

    function flush() {
      durable.timer = undefined;
      const batch = durable.events;
      const invalidated = durable.reset;
      try { writeLocal(cursorKey, durable.cursor); } catch {}
      durable.events = new Map();
      durable.reset = false;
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
      if (event.type !== "reset" && id && id === durable.cursor) return;
      if (id || event.type === "reset") durable.cursor = id || "";
      if (event.type === "message" && event.project_id && event.channel_id && event.entity_id) {
        markMessageUpdated(channelPath({ project_id: event.project_id, channel_id: event.channel_id }), event.entity_id);
      }
      if (event.type === "reset" || durable.events.size >= batchLimit) {
        durable.reset = true;
        durable.events.clear();
      } else {
        durable.events.set(eventKey(event.type, event), event);
        if (event.project_id || event.channel_id || event.type === "direct_chat") durable.events.set(eventKey(event.type), event);
        if (event.project_id && event.channel_id) durable.events.set(eventKey(event.type, { project_id: event.project_id }), event);
      }
      durable.timer ??= setTimeout(flush, 40);
    }

    function connect() {
      const connection = new EventSource(query(eventsPath, {
        after: durable.cursor,
        activity_project_id: channel ? project : "",
        activity_channel_id: project ? channel : "",
        activity_subarea_id: project && channel ? area : undefined,
      }));
      source = connection;
      let closed = false;
      const active = () => !disposed && !closed && connection === source;
      connection.onopen = () => {
        if (!active()) return;
        delay = 500;
        setStatus("live");
        setActivity(previous => ({
          selection, runs: emptyActivity, fresh: true,
          prior: previous.selection === selection ? new Map([...previous.prior, ...previous.runs].slice(-64)) : emptyActivity,
        }));
      };
      const receiveDurable = (frame: MessageEvent<string>) => { if (active()) receive(frame); };
      connection.onmessage = receiveDurable;
      for (const type of eventTypes) connection.addEventListener(type, receiveDurable as EventListener);
      if (project && channel) connection.addEventListener("activity", ((frame: MessageEvent<string>) => {
        if (!active()) return;
        const at = Date.now();
        setActivity(previous => {
          if (previous.selection !== selection) return previous;
          const runs = applyLiveActivity(previous.runs, frame.data, project, channel, previous.prior, at);
          return runs === previous.runs ? previous : { ...previous, runs };
        });
      }) as EventListener);
      connection.onerror = () => {
        if (!active()) return;
        closed = true;
        connection.close();
        setStatus("offline");
        setActivity(previous => previous.selection === selection ? { ...previous, fresh: false } : previous);
        retry = setTimeout(connect, delay);
        delay = Math.min(delay * 2, 15_000);
      };
    }

    connect();
    return () => {
      disposed = true;
      source.close();
      clearTimeout(retry);
    };
  }, [project, channel, area, selection, durable]);
  return { changes, status, activity: activity.selection === selection ? activity.runs : emptyActivity, activityFresh: activity.selection === selection && activity.fresh };
}
