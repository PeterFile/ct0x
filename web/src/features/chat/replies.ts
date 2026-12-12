import { useEffect, useMemo, useRef, useState } from "react";
import { api, channelPath, request } from "../../api/client";
import type { LiveRunActivity, LiveTool } from "../../api/liveActivity";
import type { AgentRun, Message, RunState } from "../../api/types";

type Runs = ReadonlyMap<string, LiveRunActivity>;
type Check = { member: string; through: number; waiting: boolean };
type Publication = Check & { state: RunState; reply?: string; sent?: string };

function published(message: Message | undefined, member: string, path: string) {
  return message?.source_kind === "member" && message.sender_id === member && channelPath(message) === path;
}

function pendingReply(run: LiveRunActivity, stream: LiveRunActivity) {
  const text = stream.parts.filter(part => part.kind === "text");
  const failures = new Map([...stream.parts, ...run.parts].flatMap(part =>
    part.kind === "tool" && part.tool.state === "failed" ? [[part.tool.index, part] as const] : []));
  return { ...run, closed: true, parts: [...text, ...failures.values()] };
}

function active(state: RunState) {
  return state === "starting" || state === "running" || state === "cancel_requested";
}

function usePublications(path: string, checks: Map<string, Check>, add: (messages: Message[]) => void) {
  const [records, setRecords] = useState(new Map<string, Publication>());
  const [errors, setErrors] = useState(new Set<string>());
  const requests = useRef(new Map<string, AbortController>());
  useEffect(() => {
    const pending = requests.current;
    return () => {
      for (const controller of pending.values()) controller.abort();
      pending.clear();
    };
  }, [path]);
  useEffect(() => {
    const pending = requests.current;
    for (const [id, controller] of pending) {
      if (!checks.has(id)) {
        controller.abort();
        pending.delete(id);
      }
    }
    for (const [id, check] of checks) {
      if (pending.has(id) || errors.has(id)) continue;
      const controller = new AbortController();
      const { signal } = controller;
      pending.set(id, controller);
      const failed = () => {
        if (signal.aborted) return;
        pending.delete(id);
        setErrors(previous => new Set([...previous, id].slice(-64)));
      };
      void request<AgentRun>(`${api}/me/agent-runs/${encodeURIComponent(id)}`, { signal }).then(record => {
        if (signal.aborted) return;
        if (record.id !== id || record.member_id !== check.member || channelPath(record) !== path || !record.state) {
          failed();
          return;
        }
        const reply = record.reply_message_id ?? record.reply?.id;
        const sent = record.messages?.find(item => published(item, check.member, path))?.id;
        if (record.reply && record.reply.id === reply && published(record.reply, check.member, path)) add([record.reply]);
        pending.delete(id);
        setRecords(previous => new Map([...previous, [id, { ...check, state: record.state, reply, sent }] as const].slice(-64)));
      }).catch(failed);
    }
  });
  return { records, errors, retry: () => setErrors(new Set()) };
}

export function useReplies(path: string, activity: Runs | undefined, items: Message[], add: (messages: Message[]) => void, fresh: boolean) {
  const [streams, setStreams] = useState<Runs>(new Map());
  useEffect(() => {
    if (!activity?.size) return;
    setStreams(previous => {
      const next = new Map(previous);
      for (const [id, run] of activity) {
        const failed = run.parts.some(part => part.kind === "tool" && part.tool.state === "failed");
        if (!run.closed && (failed || run.parts.some(part => part.kind === "text"))) next.set(id, run);
        else if (run.state !== "succeeded") next.delete(id);
        else if (failed) next.set(id, pendingReply(run, next.get(id) ?? run));
      }
      return new Map([...next].slice(-64));
    });
  }, [activity]);

  const messages = useMemo(() => new Map(items.map(item => [item.id, item])), [items]);
  const checks = new Map<string, Check>();
  const { records, errors, retry } = usePublications(path, checks, add);
  const visible = new Map<string, LiveRunActivity>();
  const attached = new Map<string, LiveTool[]>();
  const deferred = new Set<string>();
  const unverified = new Map<string, { member: string; text: string }>();
  const controls = new Map(activity);
  for (const [id, run] of new Map([...streams, ...activity ?? []])) {
    if (run.closed && run.state !== "succeeded") {
      visible.set(id, run);
      continue;
    }
    const stream = run.closed ? streams.get(id) : run;
    const record = records.get(id);
    const confirmed = record && !active(record.state) && record.member === run.member_id;
    const waiting = run.closed || !activity?.has(id);
    const failed = run.parts.flatMap(part => part.kind === "tool" && part.tool.state === "failed" ? [part.tool] : []);
    if (confirmed) {
      controls.delete(id);
      if (record.state !== "succeeded") {
        const last = run.parts.at(-1)!;
        visible.set(id, { ...run, closed: true, state: record.state, phase: undefined,
          parts: [...run.parts.filter(part => part.kind === "tool" && part.tool.state === "failed"),
            { kind: "receipt", at: last.at, order: last.order + 1, discardedText: false }] });
        continue;
      }
      const destination = record.reply ?? record.sent;
      if (destination && published(messages.get(destination), run.member_id, path)) {
        if (failed.length) attached.set(destination, failed);
        continue;
      }
      if (!record.reply) {
        if (failed.length) visible.set(id, { ...run, parts: run.parts.filter(part => part.kind === "tool" && part.tool.state === "failed") });
        continue;
      }
    }
    if (fresh && !confirmed && (stream || failed.length)) {
      const text = stream?.parts.flatMap(part => part.kind === "text" ? [part.value] : []).join("");
      const arrivals = stream && text ? items.filter(message => published(message, run.member_id, path) &&
        Date.parse(message.created_at) >= stream.parts[0].at && message.sequence > (record?.through ?? 0)) : [];
      if ((waiting && !record?.waiting) || arrivals.length) {
        checks.set(id, { member: run.member_id, waiting, through: arrivals.at(-1)?.sequence ?? record?.through ?? 0 });
        if (text) for (const message of arrivals) {
          if (!message.content.startsWith(text)) continue;
          if (errors.has(id)) unverified.set(id, { member: run.member_id, text });
          else deferred.add(message.id);
        }
      }
    }
    if (unverified.has(id)) {
      if (failed.length) visible.set(id, { ...run, parts: run.parts.filter(part => part.kind === "tool" && part.tool.state === "failed") });
    } else if (stream) visible.set(id, waiting ? pendingReply(run, stream) : stream);
    else if (failed.length) visible.set(id, run);
  }
  for (const record of records.values()) {
    if (record.reply) deferred.delete(record.reply);
    if (record.sent) deferred.delete(record.sent);
  }
  return {
    visible, controls, attached, unverified, retry, failure: [...errors].some(id => checks.has(id)),
    items: deferred.size ? items.filter(message => !deferred.has(message.id)) : items,
  };
}
