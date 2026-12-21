import { useState } from "react";
import { Avatar } from "../../Avatar";
import type { AgentRun } from "../../api/types";
import { totalTokens, type UsageTotals } from "../../api/usage";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { CostLimits, count, UsageSummary } from "../usage/UsageFacts";
import { badgeTone, Data, query, usePage, type PanelContext } from "./shared";
import { runStates } from "./tasks";
import "./session-logs.css";

export const sessionLogsPath = "/api/v1/me/session-logs";

export interface SessionLog extends Pick<AgentRun, "id" | "member_id" | "member_name" | "project_id" | "channel_id" |
  "session_id" | "task_id" | "reply_message_id" | "created_at" | "state"> {
  first_run_id: string;
  started_at: string;
  project_name: string;
  channel_name: string;
  task_title?: string;
  native: boolean;
  provider_id: string;
  model?: string;
  preview?: string;
  message_id?: string;
  rounds: number;
  failed_rounds: number;
  failed_tools?: boolean;
  incomplete_usage_runs?: number;
  usage: UsageTotals;
}

function subject(log: SessionLog) {
  return log.task_title || log.preview || (log.task_id ? "任务会话" : "频道聊天");
}

function tokens(log: SessionLog) {
  if (!log.usage?.calls && !log.usage?.aggregates) return "用量未知";
  return (log.incomplete_usage_runs ? "已记录 " : "") + count(totalTokens(log.usage)) + " Token";
}

function Activity({ log }: { log: SessionLog }) {
  return <span className="log-activity">
    <span data-tone={badgeTone(log.state)}>{runStates[log.state]}</span>
    {log.failed_rounds > 0 && log.rounds > 1 && <span data-tone="danger">{log.failed_rounds} 轮异常</span>}
    {log.failed_tools && <span data-tone="danger">有操作失败</span>}
  </span>;
}

export function SessionRow({ log, member }: { log: SessionLog; member?: string }) {
  return <span className="log-row">
    {member && <Avatar id={log.member_id} size={28} />}
    <span className="log-copy">
      <strong title={subject(log)}>{subject(log)}</strong>
      {member && <span>{member} · {log.project_name} / #{log.channel_name}</span>}
      <span>{!log.native && "无原生标识 · "}{log.model || log.provider_id} · {log.rounds} 轮 · {tokens(log)}</span>
    </span>
    <span className="log-end">
      <time dateTime={log.created_at} title={formatDateTime(log.created_at)}>{formatShortDateTime(log.created_at)}</time>
      <Activity log={log} />
    </span>
  </span>;
}

type LogProps = { log: SessionLog; context: PanelContext; selected?: string; onSelect?: (item: SessionLog) => void };

function RoundList({ log, context, selected, onSelect }: LogProps) {
  const rounds = usePage<SessionLog>(context, log.rounds > 1 ? query(sessionLogsPath, {
    project_id: log.project_id, channel_id: log.channel_id, session_id: log.session_id, anchor_run_id: log.first_run_id, limit: "10",
  }) : "", undefined, true, "更早的轮次");
  const items = log.rounds > 1 ? rounds.data?.items : [log];
  return <Data {...rounds} data={items} label="会话轮次">
    <ol className="log-rounds" aria-label="会话轮次">
      {items?.map(item => {
        const { project_id, channel_id } = item;
        const jump = (message_id: string | undefined, text: string) => message_id && channel_id && context.onMessageJump &&
          <button type="button" className="button-link" onClick={() => context.onMessageJump?.({ project_id, channel_id, message_id })}>{text}</button>;
        const row = <>
          <span className="log-copy">
            <strong>{item.preview || subject(item)}</strong>
            <span>{formatDateTime(item.created_at)} · {tokens(item)}</span>
          </span>
          <Activity log={item} />
        </>;
        return <li key={item.id}>
          {onSelect ? <button type="button" className="log-round" aria-pressed={selected === item.id} onClick={() => onSelect(item)}>{row}</button> :
            <><div className="log-round">{row}</div><div className="log-links">{jump(item.message_id, "定位消息")}{jump(item.reply_message_id, "查看答复")}</div></>}
        </li>;
      })}
    </ol>
    {items && !items.length && <p>暂无可查看的轮次。</p>}
    {rounds.controls}
  </Data>;
}

export function SessionOverview(props: LogProps) {
  const { log, selected } = props;
  const [open, setOpen] = useState(false);
  return <div className="log-overview">
    <h3>{subject(log)}</h3>
    <p>{log.project_name} / #{log.channel_name} · {log.provider_id} · {log.native ? "原生会话" : "无原生标识"}</p>
    <p>开始于 {formatDateTime(log.started_at)}{log.rounds > 1 && " · 最近运行 " + formatShortDateTime(log.created_at)}</p>
    <div className="log-totals">
      <strong>{log.rounds} 轮</strong>
      <span>{tokens(log)}</span>
      <span>最近一轮</span><Activity log={log} />
    </div>
    {!!(log.usage?.calls || log.usage?.aggregates) && <details>
      <summary>运行用量与费用<CostLimits totals={log.usage} /></summary>
      {!!log.incomplete_usage_runs && <p>{log.incomplete_usage_runs} 轮用量不完整，仅统计已记录的消耗。</p>}
      <UsageSummary totals={log.usage} showTotal={false} />
    </details>}
    {log.rounds > 1 && <details open={open} onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>切换轮次{selected !== log.id && " · 正在查看历史轮次"}</summary>
      {open && <RoundList {...props} onSelect={item => { props.onSelect?.(item); setOpen(false); }} />}
    </details>}
  </div>;
}

function SidebarLog({ log, context }: LogProps) {
  const [open, setOpen] = useState(false);
  return <details className="log-entry" open={open} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary><SessionRow log={log} /></summary>
    {open && <RoundList context={context} log={log} />}
  </details>;
}

export function SidebarLogs({ context, sessionID }: { context: PanelContext; sessionID: string }) {
  const logs = usePage<SessionLog>(context, query(sessionLogsPath, { ...context.scope, session_id: sessionID, limit: "5" }), undefined, true, "更早的会话");
  return <section className="session-logs" aria-label="会话日志">
    <h4>会话日志</h4>
    <Data {...logs} label="会话日志">
      {logs.data?.items.map(log => <SidebarLog key={log.first_run_id} context={context} log={log} />)}
      {!logs.data?.items.length && <p className="session-note">暂无运行记录。</p>}
      {logs.controls}
    </Data>
  </section>;
}
