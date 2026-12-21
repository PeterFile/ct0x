import { useEffect, useMemo, useRef, useState } from "react";
import { api, channelPath, request } from "../../api/client";
import type { LivePart, LiveRunActivity, LiveTool } from "../../api/liveActivity";
import type { AgentRun, Decision, Message, ReplySteps, RunState, Task } from "../../api/types";

type Runs = ReadonlyMap<string, LiveRunActivity>;
type Check = { member: string; through: number; waiting: boolean };
type Waiting = { author: string; task?: string; deadline: number; source?: Message; single?: Decision };
type Publication = Check & { state: RunState; reply?: string; sent?: string; steps?: ReplySteps; more?: boolean };

function summarize(turn_id: string, state: RunState, tools?: LiveTool[], cropped = false): ReplySteps | undefined {
  if (!tools?.length) return;
  const failed = tools.filter(tool => tool.state === "failed").length;
  const uncertain = tools.filter(tool => tool.state === "pending" || tool.state === "running").length;
  return { turn_id, state, tools, count: tools.length, failed, uncertain, cropped };
}

function published(message: Message | undefined, member: string, path: string) {
  return message?.source_kind === "member" && message.sender_id === member && channelPath(message) === path;
}

function waitingQuestions(path: string, messages: Map<string, Message>, decisions?: ReadonlyMap<string, Decision>) {
  const result = new Map<string, Waiting>();
  if (!decisions) return result;
  for (const [id, d] of decisions) {
    const turn = d.author_turn_id;
    const deadline = d.expires_at ? Date.parse(d.expires_at) : Infinity;
    const source = messages.get(id);
    if (!turn || d.status !== "open" || d.kind !== "decision" || d.source_message_id !== id ||
        d.owner_member_id !== d.author_member_id || channelPath(d) !== path || !(deadline > Date.now()) ||
        (d.question.action && d.question.action !== "native_reply") ||
        (source && (!published(source, d.author_member_id, path) || source.task_id !== d.task_id))) continue;
    const other = result.get(turn);
    result.set(turn, { author: d.author_member_id, task: d.task_id, deadline: Math.max(deadline, other?.deadline ?? 0),
      single: other ? undefined : d,
      source: (source?.sequence ?? 0) > (other?.source?.sequence ?? 0) ? source : other?.source });
  }
  return result;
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

function reconcile(steps: ReplySteps, state?: RunState): ReplySteps {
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
        if (steps) {
          steps.task_id = record.task_id;
          steps.elapsed_ms = record.elapsed_ms;
        }
        if (record.reply && record.reply.id === reply && published(record.reply, check.member, path)) {
          add([{ ...record.reply, reply_steps: steps }]);
        }
        pending.delete(id);
        setRecords(previous => new Map([...previous, [id, { ...check, state: record.state, reply, sent, steps, more: !!record.activity_next_cursor }] as const].slice(-64)));
      }).catch(failed);
    }
  });
  return { records, errors, retry: () => setErrors(new Set()) };
}

export function useReplies(path: string, activity: Runs | undefined, items: Message[], add: (messages: Message[]) => void, fresh: boolean,
  decisions?: ReadonlyMap<string, Decision>, task?: Task) {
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
  const questions = useMemo(() => waitingQuestions(path, messages, decisions), [path, messages, decisions]);
  const posted = useMemo(() => new Map(items.flatMap(item =>
    item.reply_steps ? [[item.reply_steps.turn_id, item] as const] : [])), [items]);
  const checks = new Map<string, Check>();
  const { records, errors, retry } = usePublications(path, checks, add);
  useEffect(() => {
    const missing: Message[] = [];
    for (const [turn, { source, task }] of questions) {
      const record = records.get(turn);
      if (source && !posted.has(turn) && record?.steps && record.steps.task_id === task &&
          record.member === source.sender_id && !active(record.state) && !record.reply && !record.sent && !record.more) {
        missing.push({ ...source, reply_steps: { ...record.steps, question_message_id: source.id } });
      }
    }
    if (missing.length) add(missing);
  }, [questions, posted, records, add]);
  const visible = new Map<string, LiveRunActivity>();
  const attached = new Map<string, ReplySteps>();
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
    if (run.closed && run.attempt_id && run.subarea_id && task?.id === run.subarea_id &&
        (run.state === "failed" || run.state === "failed_reconciled" || run.state === "not_started" || run.state === "truncated") &&
        (task.status === "completed" || (task.active_attempt_id && task.active_attempt_id !== run.attempt_id))) {
      controls.delete(id);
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
    waitingFor(message: Message, steps: ReplySteps) {
      const q = questions.get(steps.turn_id);
      return q && q.author === message.sender_id && q.task === (steps.task_id ?? message.task_id) ? q : undefined;
    },
    visible, controls, attached, unverified, retry, failure: [...errors].some(id => checks.has(id)),
    items: deferred.size ? items.filter(message => !deferred.has(message.id)) : items,
  };
}
