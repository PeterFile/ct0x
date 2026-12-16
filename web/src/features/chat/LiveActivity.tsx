import { lazy, Suspense, useMemo, useState, type ReactNode } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { ActiveAvatar } from "../members/MemberAvatar";
import { liveStatusLabel, phases, statuses } from "./liveStatus";
import { Icon } from "../../Icon";
import { api, channelPath, errorText, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import { publicTool, type LivePart, type LiveRunActivity, type LiveTool } from "../../api/liveActivity";
import type { AgentRun, Attempt, Member, Message, ReplySteps } from "../../api/types";
import { MessageContent } from "./MessageContent";
import type { PreviewReference } from "./MessageContent";
import { toolAction } from "../toolAction";
import { recipientNames } from "./mentions";
import { useDecisionExpiry } from "../inbox/Inbox";
import { duration } from "../trace/trace";
import "./live.css";

const TraceDialog = lazy(() => import("../trace/TraceDialog").then(module => ({ default: module.TraceDialog })));
const icons = { read: "file", write: "write", edit: "edit", command: "terminal", connector: "providers", tool: "settings" } as const;
const toolStatus = { pending: "等待执行", running: "进行中", succeeded: "已完成", failed: "失败" };
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit" });

type Stop = "pending" | "waiting" | { error: string };
type Row = Exclude<LivePart, { kind: "tool" | "phase" }> | { kind: "tools"; order: number; tools: LiveTool[] };
type Segment = { slot: number; run: LiveRunActivity; first: LivePart; rows: Row[] };

type HistoryRow = { at: number; message?: Message };

function segments(activity: ReadonlyMap<string, LiveRunActivity>, history: readonly HistoryRow[]) {
  const result: Segment[] = [];
  for (const run of activity.values()) {
    let segment: Segment | undefined;
    let slot = 0;
    let hasText = false;
    for (const part of run.parts) {
      if (part.kind === "phase" || (part.kind === "receipt" && run.state === "succeeded")) continue;
      while (slot < history.length && history[slot].at <= part.at) slot++;
      if (!segment || (!hasText && part.kind === "text" && slot !== segment.slot)) {
        segment = { slot, run, first: part, rows: [] };
        result.push(segment);
      }
      const last = segment.rows.at(-1);
      if (part.kind === "text") hasText = true;
      if (part.kind === "text" && last?.kind === "text") {
        segment.rows[segment.rows.length - 1] = { ...last, value: last.value + part.value };
      } else if (part.kind !== "tool") segment.rows.push(part);
      else if (last?.kind === "tools") last.tools.push(part.tool);
      else segment.rows.push({ kind: "tools", order: part.order, tools: [part.tool] });
    }
  }
  return result.sort((a, b) => a.slot - b.slot || a.first.order - b.first.order);
}

function ToolRows({ tools }: { tools: LiveTool[] }) {
  return tools.map(tool => {
    const { name, detail: target } = toolAction(tool);
    return <details className="live-tool" key={tool.index} data-state={tool.uncertain ? "uncertain" : tool.state}
      aria-label={`工具操作 · ${name} · 第 ${tool.index} 项`}>
      <summary>
        <Icon name={icons[tool.kind]} size={16} />
        <span className="live-action">
          <span>{name}</span>
          {target && <span className="live-target">{target}</span>}
        </span>
        <span className="live-tool-status">{tool.uncertain ? "结果待核对" : toolStatus[tool.state]}</span>
        <Icon name="down" size={14} />
      </summary>
      <p>第 {tool.index} 项{tool.name && tool.name !== name && tool.name !== target && ` · ${tool.name}`}
        {tool.state === "failed" && "。此操作未成功，请查看运行日志核对影响后再重试。"}
      </p>
    </details>;
  });
}

function Tools({ tools }: { tools: LiveTool[] }) {
  const completed = tools.filter(tool => tool.state === "succeeded");
  const failures = tools.filter(tool => tool.state === "failed").length;
  return <div className="live-tools" role="group" aria-label="工具进度">
    {completed.length > 0 && tools.length > 1 ? <>
      <details className="live-successes">
        <summary>
          <Icon name="check" size={16} />
          <span>已完成 {completed.length} 项</span>
          {failures > 0 && <span className="live-failures">{failures} 项失败</span>}
          <Icon name="down" size={14} />
        </summary>
        <ToolRows tools={completed} />
      </details>
      <ToolRows tools={tools.filter(tool => tool.state !== "succeeded")} />
    </> : <ToolRows tools={tools} />}
  </div>;
}

export function ReplyProgress({ message, steps, memberLabel, waitingUntil, children }: {
  message: Message; steps: ReplySteps; memberLabel: string; waitingUntil: number; children: ReactNode;
}) {
  const waiting = !useDecisionExpiry(waitingUntil);
  const [tracing, setTracing] = useState(false);
  const preview = waiting ? steps.tools?.slice(-12) : undefined;
  const inline = waiting || steps.state !== "succeeded" || !!steps.failed || !!steps.uncertain;
  const progress = <div className="reply-progress" role="group" aria-label="回复步骤">
    <button type="button" className="reply-trace" aria-haspopup="dialog" title="查看追踪" onClick={() => setTracing(true)}>
      <span className="sr-only">查看追踪</span>
      <span>{steps.cropped && "已记录 "}{steps.count} 个步骤{steps.cropped && "，部分省略"}</span>
      {!!steps.failed && <span className="reply-failed">{steps.failed} 个失败</span>}
      {!!steps.uncertain && <span className="reply-uncertain">{steps.uncertain} 个待核对</span>}
      {steps.elapsed_ms !== undefined && <span>{duration(steps.elapsed_ms)}</span>}
      {statuses[steps.state] && <span>{statuses[steps.state]}</span>}
      {waiting && <span>等待回答</span>}
      <Icon name="down" size={14} />
    </button>
    {!!preview?.length && <>
      {preview.length < steps.count && <p>显示最近 {preview.length} 项，查看追踪可核对其余步骤。</p>}
      <ToolRows tools={preview.map(raw => ({
        ...publicTool(raw), uncertain: raw.state === "running" || raw.state === "pending",
      }))} />
    </>}
    {tracing && <ReplyTrace message={message} steps={steps} memberLabel={memberLabel} onClose={() => setTracing(false)} />}
  </div>;
  return <div className={inline ? "message-footer" : "message-actions"}>
    {progress}
    <div className={inline ? "message-actions" : "message-buttons"}>{children}</div>
  </div>;
}

function ReplyTrace({ message, steps, memberLabel, onClose }: {
  message: Message; steps: ReplySteps; memberLabel: string; onClose: () => void;
}) {
  const [retry, setRetry] = useState(0);
  const { data, error } = useQuery<AgentRun>(`${api}/me/agent-runs/${encodeURIComponent(steps.turn_id)}`, retry);
  const reply = data?.reply_message_id ?? data?.reply?.id ?? data?.messages?.[0]?.id ??
    (data?.task_id === message.task_id && !data?.activity_next_cursor ? steps.question_message_id : undefined);
  const matched = data && data.id === steps.turn_id && data.member_id === message.sender_id &&
    channelPath(data) === channelPath(message) && reply === message.id;
  const run = matched && data.receipt?.tools?.length === steps.count ? data : undefined;
  if (!run && (error || data)) return <p role="alert">
    无法核对本轮步骤。<button type="button" onClick={() => setRetry(n => n + 1)}>重试</button>
  </p>;
  const loading = <p role="status">正在读取追踪…</p>;
  return run ? <Suspense fallback={loading}>
    <TraceDialog run={run} memberLabel={memberLabel} onClose={onClose} />
  </Suspense> : loading;
}

function StoppedReply({ run, path }: { run: LiveRunActivity; path: string }) {
  const { data, error } = useQuery<AgentRun>(`${api}/me/agent-runs/${encodeURIComponent(run.turn_id)}`, run.sequence);
  if (error || !data || data.id !== run.turn_id || data.member_id !== run.member_id || data.state !== run.state ||
      channelPath(data) !== path) return statuses.aborted;
  if (data.reply_message_id || data.reply || data.messages?.length) return "已停止，本轮已有消息发出";
  return data.activity_next_cursor ? statuses.aborted : "已停止，未完成的回复未发送";
}

type RunProps = {
  activity?: ReadonlyMap<string, LiveRunActivity>;
  path: string;
  names: ReadonlyMap<string, Member>;
};

export function RunControls({ activity, fresh, path, names, onSteer, steerMember, steerEnabled }: RunProps & {
  fresh: boolean;
  onSteer?: (run: LiveRunActivity) => void;
  steerMember?: string;
  steerEnabled?: boolean;
}) {
  const labels = useMemo(() => recipientNames([...names.values()]), [names]);
  const [stops, setStops] = useState(new Map<string, Stop>());
  async function stop(run: LiveRunActivity) {
    const project = path.slice(0, path.lastIndexOf("/channels/"));
    setStops(previous => {
      const next = new Map([...previous].filter(([id]) => activity?.has(id) && !activity.get(id)?.closed));
      return next.set(run.turn_id, "pending");
    });
    try {
      await request<Attempt>(`${project}/attempts/${encodeURIComponent(run.attempt_id || run.turn_id)}/cancel`, { method: "POST", body: null });
      setStops(previous => new Map(previous).set(run.turn_id, "waiting"));
    } catch (failure) {
      setStops(previous => new Map(previous).set(run.turn_id, { error: errorText(failure) }));
    }
  }

  const active = [...activity?.values() ?? []].filter(run => !run.closed);
  if (!active.length) return null;
  return <section className="live-controls" aria-label="回复进度">
    {active.map(run => {
      const member = labels.get(run.member_id)?.recipient ?? "成员";
      const parallel = active.some(other => other !== run && other.member_id === run.member_id);
      const target = parallel ? `${member} · ${run.attempt_id ? "任务 " + run.attempt_id : "聊天"}` : member;
      const stopping = stops.get(run.turn_id);
      const ongoing = stopping !== "waiting" && (run.state === "starting" || run.state === "running");
      const status = liveStatusLabel(run, fresh, stopping === "waiting");
      return <div key={run.turn_id} className="live-progress" role="group" aria-label={target}>
        <ActiveAvatar member={names.get(run.member_id)} id={run.member_id} name={member} size={22} />
        <MemberName id={run.member_id}>{target}</MemberName>
        <span role="status" className="live-status">
          {status === phases.thinking && <span className="live-thinking" aria-hidden="true"><i /><i /><i /></span>}
          {status}
        </span>
        {ongoing && <div className="live-actions">
          <button type="button" title={`停止${target}的本轮运行`} disabled={stopping === "pending" || !fresh}
            onClick={() => void stop(run)}>
            <Icon name="stop" size={15} />{stopping === "pending" ? "正在请求停止…" : "停止运行"}
          </button>
          {fresh && run.steerable && onSteer && (!steerMember || steerMember === run.member_id) &&
            <button type="button" disabled={!steerEnabled || stopping === "pending"} onClick={() => onSteer(run)}>补充到当前回复</button>}
        </div>}
        {ongoing && typeof stopping === "object" && <p role="alert">{stopping.error}</p>}
      </div>;
    })}
  </section>;
}

export function LiveActivity<T extends HistoryRow>({ activity, path, names, administratorId, onPreview, history = [], children }: RunProps & {
  history?: readonly T[];
  children?: (row: T, interrupted: boolean) => ReactNode;
  administratorId?: string;
  onPreview: (reference: PreviewReference) => void;
}) {
  const labels = useMemo(() => recipientNames([...names.values()]), [names]);
  function renderRun({ run, first, rows }: Segment) {
    const member = labels.get(run.member_id)?.recipient ?? "成员";
    const hasText = rows.some(row => row.kind === "text");
    return <article className="live-run" data-state={run.state} data-turn={run.turn_id} data-part={first.order} data-compact={!hasText}
      key={run.turn_id + "-" + first.order}>
      {hasText && (run.closed ? <Avatar id={run.member_id} /> : <ActiveAvatar member={names.get(run.member_id)} id={run.member_id} name={member} />)}
      <div>
        <header>
          <MemberName id={run.member_id}>{member}</MemberName>
          {hasText && <span className="app-badge">{administratorId === run.member_id ? "管理员" : "应用"}</span>}
          <time dateTime={new Date(first.at).toISOString()} title="接收时间">{clock.format(first.at)}</time>
        </header>
        {run.cropped && first === run.parts[0] && <small>显示最新片段</small>}
        {rows.map(row => {
          if (row.kind === "tools") return <Tools key={row.order} tools={row.tools} />;
          if (row.kind === "text") return <MessageContent key={row.order} content={row.value} path={path} onPreview={onPreview} />;
          const stopped = row.discardedText && (run.state === "aborted" || run.state === "aborted_after_crash");
          return <div key={row.order} className="live-progress">
            <span className="live-status" role="status">{stopped ? <StoppedReply run={run} path={path} /> : liveStatusLabel(run, true)}</span>
            {row.reason && <p>{row.reason}</p>}
          </div>;
        })}
      </div>
    </article>;
  }

  const runs = activity ? segments(activity, history) : [];
  const timeline: ReactNode[] = [];
  let next = 0;
  for (let slot = 0; slot <= history.length; slot++) {
    const start = next;
    while (next < runs.length && runs[next].slot === slot) next++;
    if (next > start) {
      const first = runs[start];
      timeline.push(<section className="live-activity" aria-label="当前运行" key={`live:${first.run.turn_id}:${first.first.order}`}>
        {runs.slice(start, next).map(renderRun)}
      </section>);
    }
    if (children && slot < history.length) {
      const row = history[slot];
      const interrupted = runs.slice(start, next).some(segment => segment.rows.some(part =>
        part.kind === "receipt" || (part.kind === "text" &&
          (row.message?.source_kind !== "member" || row.message.sender_id !== segment.run.member_id))));
      timeline.push(children(row, interrupted));
    }
  }
  return timeline;
}
