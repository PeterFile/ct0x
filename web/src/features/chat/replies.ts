import { useEffect, useMemo, useRef, useState } from "react";
import { api, channelPath, request } from "../../api/client";
import type { LivePart, LiveRunActivity, LiveTool } from "../../api/liveActivity";
import type { AgentRun, Message, ReplySteps, RunState } from "../../api/types";

type Runs = ReadonlyMap<string, LiveRunActivity>;
type Check = { member: string; through: number; waiting: boolean };
export type PublishedSteps = ReplySteps & { tools?: LiveTool[] };
type Publication = Check & { state: RunState; reply?: string; sent?: string; steps?: PublishedSteps };

function summarize(turn_id: string, state: RunState, tools?: LiveTool[], cropped = false): PublishedSteps | undefined {
  if (!tools?.length) return;
  const failed = tools.filter(tool => tool.state === "failed").length;
  const uncertain = tools.filter(tool => tool.state === "pending" || tool.state === "running").length;
  return { turn_id, state, tools, count: tools.length, failed, uncertain, cropped };
}

function published(message: Message | undefined, member: string, path: string) {
  return message?.source_kind === "member" && message.sender_id === member && channelPath(message) === path;
}

function unresolved(part: LivePart): part is Extract<LivePart, { kind: "tool" }> {
  return part.kind === "tool" && (part.tool.state === "failed" || !!part.tool.uncertain);
}

function pendingReply(run: LiveRunActivity, stream: LiveRunActivity) {
  const text = stream.parts.filter(part => part.kind === "text");
  const issues = new Map([...stream.parts, ...run.parts].flatMap(part =>
    unresolved(part) ? [[part.tool.index, part] as const] : []));
  return { ...run, closed: true, parts: [...text, ...issues.values()] };
}

function reconcile(steps: PublishedSteps, state?: RunState): PublishedSteps {
  if (steps.state === "unknown" && (state === "failed_reconciled" || state === "aborted_after_crash")) return { ...steps, state };
  return steps;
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
        const steps = summarize(id, record.state, record.receipt?.tools, record.receipt?.tools_cropped);
        if (record.reply && record.reply.id === reply && published(record.reply, check.member, path)) {
          add([{ ...record.reply, reply_steps: steps }]);
        }
        pending.delete(id);
        setRecords(previous => new Map([...previous, [id, { ...check, state: record.state, reply, sent, steps }] as const].slice(-64)));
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
        if (!run.closed && run.parts.some(part => part.kind === "tool" || part.kind === "text")) next.set(id, run);
        else if (run.state !== "succeeded") next.delete(id);
        else if (run.parts.some(unresolved)) next.set(id, pendingReply(run, next.get(id) ?? run));
      }
      return new Map([...next].slice(-64));
    });
  }, [activity]);

  const messages = useMemo(() => new Map(items.map(item => [item.id, item])), [items]);
  const posted = useMemo(() => new Map(items.flatMap(item =>
    item.reply_steps ? [[item.reply_steps.turn_id, item] as const] : [])), [items]);
  const checks = new Map<string, Check>();
  const { records, errors, retry } = usePublications(path, checks, add);
  const visible = new Map<string, LiveRunActivity>();
  const attached = new Map<string, PublishedSteps>();
  const deferred = new Set<string>();
  const unverified = new Map<string, { member: string; text: string }>();
  const controls = new Map(activity);
  for (const [id, run] of new Map([...streams, ...activity ?? []])) {
    const message = posted.get(id);
    if (message?.reply_steps && published(message, run.member_id, path)) {
      controls.delete(id);
      attached.set(message.id, reconcile(message.reply_steps, run.state));
      continue;
    }
    const stream = run.closed ? streams.get(id) : run;
    const record = records.get(id);
    const confirmed = record && !active(record.state) && record.member === run.member_id;
    if (run.closed && run.state !== "succeeded" && !confirmed) {
      visible.set(id, run);
      if (fresh && run.state && !record?.waiting && run.parts.some(part => part.kind === "tool") &&
          items.some(item => published(item, run.member_id, path))) {
        checks.set(id, { member: run.member_id, waiting: true, through: 0 });
      }
      continue;
    }
    const waiting = run.closed || !activity?.has(id);
    const issues = run.parts.filter(unresolved);
    if (confirmed) {
      controls.delete(id);
      const destination = record.reply ?? record.sent;
      if (destination && published(messages.get(destination), run.member_id, path)) {
        const steps = record.steps ?? summarize(id, record.state, issues.map(part => part.tool));
        if (steps) attached.set(destination, reconcile(steps, run.state));
        if (steps || record.state === "succeeded") continue;
      }
      if (record.state !== "succeeded") {
        const last = run.parts.at(-1)!;
        visible.set(id, run.closed ? run : { ...run, closed: true, state: record.state, phase: undefined,
          parts: [...issues, { kind: "receipt", at: last.at, order: last.order + 1, discardedText: false }] });
        continue;
      }
      if (!record.reply) {
        if (issues.length) visible.set(id, { ...run, parts: issues });
        continue;
      }
    }
    if (fresh && !confirmed && (stream || issues.length)) {
      const text = stream?.parts.flatMap(part => part.kind === "text" ? [part.value] : []).join("");
      const arrivals = stream && text ? items.filter(message => published(message, run.member_id, path) &&
        Date.parse(message.created_at) >= stream.parts[0].at && message.sequence > (record?.through ?? 0)) : [];
      if ((waiting && !record?.waiting) || arrivals.length) {
        checks.set(id, { member: run.member_id, waiting, through: arrivals.at(-1)?.sequence ?? record?.through ?? 0 });
        if (text) for (const message of arrivals) {
          if (message.reply_steps || !message.content.startsWith(text)) continue;
          if (errors.has(id)) unverified.set(id, { member: run.member_id, text });
          else deferred.add(message.id);
        }
      }
    }
    if (unverified.has(id)) {
      if (issues.length) visible.set(id, { ...run, parts: issues });
    } else if (stream) visible.set(id, waiting ? pendingReply(run, stream) : stream);
    else if (issues.length) visible.set(id, run);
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
