import { useState, type ReactNode } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { api, channelPath, errorText, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { LivePart, LiveRunActivity, LiveTool } from "../../api/liveActivity";
import type { AgentRun, Attempt, Member } from "../../api/types";
import { MessageContent } from "./MessageContent";
import type { PreviewReference } from "./MessageContent";
import "./live.css";

const statuses = {
  starting: "等待启动",
  running: "执行中",
  cancel_requested: "等待停止回执",
  unknown: "运行结果待核对",
  not_started: "运行未能启动",
  succeeded: "本轮运行结束",
  failed: "运行失败",
  aborted: "已停止",
  truncated: "回复未完成",
  failed_reconciled: "运行失败",
  aborted_after_crash: "已停止",
};

const phases = {
  thinking: "正在思考",
  responding: "正在回复",
  working: "正在执行",
  awaiting_receipt: "执行中，等待提供方回执",
  checking_receipt: "正在核对执行回执",
};
const actions = { read: "读取文件", write: "写入文件", edit: "编辑文件", command: "运行命令", connector: "调用连接器", tool: "调用工具" };
const icons = { read: "file", write: "artifacts", edit: "edit", command: "terminal", connector: "providers", tool: "settings" } as const;
const toolStatus = { pending: "等待执行", running: "进行中", succeeded: "已完成", failed: "失败" };
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit" });

type Stop = "pending" | "waiting" | { error: string };
type Row = Exclude<LivePart, { kind: "tool" }> | { kind: "tools"; order: number; tools: LiveTool[] };
type Segment = { slot: number; run: LiveRunActivity; first: LivePart; rows: Row[]; current: boolean };

type HistoryRow = { at: number };

function segments(activity: ReadonlyMap<string, LiveRunActivity>, history: readonly HistoryRow[]) {
  const ordered = [...activity.values()].flatMap(run => run.parts.map(part => ({ run, part })));
  ordered.sort((a, b) => a.part.order - b.part.order);
  const result: Segment[] = [];
  let slot = 0;
  for (const { run, part } of ordered) {
    while (slot < history.length && history[slot].at <= part.at) slot++;
    if (run.state === "succeeded" && run.parts.length === 1 && slot < history.length) continue;
    let segment = result.at(-1);
    if (segment?.run !== run || segment.slot !== slot) {
      segment = { slot, run, first: part, rows: [], current: false };
      result.push(segment);
    }
    segment.current = part === run.parts.at(-1);
    const last = segment.rows.at(-1);
    if (part.kind !== "tool") segment.rows.push(part);
    else if (part.tool.state === "succeeded" && last?.kind === "tools" && last.tools[0].state === "succeeded") {
      last.tools.push(part.tool);
    } else segment.rows.push({ kind: "tools", order: part.order, tools: [part.tool] });
  }
  return result;
}

function Tools({ tools }: { tools: LiveTool[] }) {
  const rows = tools.map(tool => <div className="live-tool" key={tool.index} data-state={tool.state}
    role="group" aria-label={`工具操作 · ${tool.name || actions[tool.kind]}`}>
    <Icon name={icons[tool.kind]} size={16} />
    <div><span>{tool.name || actions[tool.kind]}</span>{tool.summary && <span>{tool.summary}</span>}</div>
    <span>{toolStatus[tool.state]}</span>
  </div>);
  if (tools.length === 1) return rows;
  return <details className="live-successes">
    <summary><Icon name="down" size={16} />已完成 {tools.length} 项工具操作</summary>
    {rows}
  </details>;
}

export function liveStatusLabel(run: LiveRunActivity, fresh: boolean, stop?: Stop) {
  if (run.state === "cancel_requested" || (!run.closed && stop === "waiting")) return statuses.cancel_requested;
  if (!fresh && !run.closed) return "正在恢复运行进度";
  if (run.phase && (run.phase !== "thinking" || run.state !== "starting")) return phases[run.phase];
  return run.state ? statuses[run.state] : "等待进度";
}

function StoppedReply({ run, path }: { run: LiveRunActivity; path: string }) {
  const { data, error } = useQuery<AgentRun>(`${api}/me/agent-runs/${encodeURIComponent(run.turn_id)}`, run.sequence);
  if (error || !data || data.id !== run.turn_id || data.member_id !== run.member_id || data.state !== run.state ||
      channelPath(data) !== path) return statuses.aborted;
  if (data.reply_message_id || data.reply || data.messages?.length) return "已停止，本轮已有消息发出";
  return data.activity_next_cursor ? statuses.aborted : "已停止，未完成的回复未发送";
}

export function LiveActivity<T extends HistoryRow>({ activity, fresh, path, names, onPreview, onSteer, steerMember, steerEnabled, history = [], children }: {
  activity?: ReadonlyMap<string, LiveRunActivity>;
  history?: readonly T[];
  children?: (row: T, afterActivity: boolean) => ReactNode;
  fresh: boolean;
  path: string;
  names: ReadonlyMap<string, Member>;
  onPreview: (reference: PreviewReference) => void;
  onSteer?: (run: LiveRunActivity) => void;
  steerMember?: string;
  steerEnabled?: boolean;
}) {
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

  function renderRun({ run, first, rows, current }: Segment) {
    const owner = names.get(run.member_id);
    const member = owner?.name || "成员";
    const sharedName = owner?.name && owner.role && Array.from(names.values()).some(other => other.id !== owner.id && other.name === owner.name);
    const stopping = stops.get(run.turn_id);
    const ongoing = current && !run.closed && stopping !== "waiting" && (run.state === "starting" || run.state === "running");
    const status = liveStatusLabel(run, fresh, stopping);
    const last = rows.at(-1);
    const standalone = last?.kind === "phase" || last?.kind === "receipt";
    const checkReply = last?.kind === "receipt" && last.discardedText && (run.state === "aborted" || run.state === "aborted_after_crash");
    const progress = <>
      <span role="status" className="live-status">
        {status === phases.thinking && <span className="live-thinking" aria-hidden="true"><i /><i /><i /></span>}
        {checkReply ? <StoppedReply run={run} path={path} /> : status}
      </span>
      {ongoing && <div className="live-actions">
        <button type="button" title={`停止${member}的本轮运行`} disabled={stopping === "pending" || !fresh} onClick={() => void stop(run)}>
          <Icon name="stop" size={15} />{stopping === "pending" ? "正在请求停止…" : "停止运行"}
        </button>
        {fresh && run.steerable && onSteer && (!steerMember || steerMember === run.member_id) &&
          <button type="button" disabled={!steerEnabled || stopping === "pending"} onClick={() => onSteer(run)}>补充到当前回复</button>}
      </div>}
    </>;
    return <article className="live-run" data-state={run.state} data-turn={run.turn_id} data-part={first.order} key={run.turn_id + "-" + first.order}>
      <Avatar id={run.member_id} />
      <div>
        <header>
          <MemberName id={run.member_id}>{member}{sharedName && ` · ${owner.role}`}</MemberName>
          <span className="app-badge">应用</span>
          <time dateTime={new Date(first.at).toISOString()} title="接收时间">{clock.format(first.at)}</time>
          {current && !standalone && progress}
        </header>
        {run.cropped && first === run.parts[0] && <small>显示最新片段</small>}
        {rows.map(row => {
          if (row.kind === "tools") return <Tools key={row.order} tools={row.tools} />;
          if (row.kind === "text") return <MessageContent key={row.order} content={row.value} path={path} onPreview={onPreview} />;
          return <div key={row.order} className="live-progress">
            {progress}
            {row.kind === "receipt" && row.reason && <p>{row.reason}</p>}
          </div>;
        })}
        {ongoing && typeof stopping === "object" && <p role="alert">{stopping.error}</p>}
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
    if (children && slot < history.length) timeline.push(children(history[slot], next > start));
  }
  return timeline;
}
