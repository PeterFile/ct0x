import { useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import type { AgentRun } from "../../api/types";
import { totalTokens, type UsageTotals } from "../../api/usage";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { CostLimits, count, UsageSummary } from "../usage/UsageFacts";
import { badgeTone, Data, PickList, query, usePage, type PanelContext } from "./shared";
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

export function LogTime({ value }: { value: string }) {
  if (!value) return <>未记录</>;
  const year = new Date(value).getUTCFullYear();
  const valid = year > 1;
  return <button type="button" className="button-link log-time" data-tip={value} data-tip-on-click aria-description={value}>
    {valid ? <time dateTime={value}>{formatDateTime(value)}</time> : Number.isNaN(year) ? "无效时间" : "未记录"}
  </button>;
}

function Activity({ log, showDate, hideState }: { log: SessionLog; showDate?: boolean; hideState?: boolean }) {
  return <span className="log-activity">
    {!hideState && <span data-tone={badgeTone(log.state)}>{runStates[log.state] ?? "状态未知"}</span>}
    {showDate && <time dateTime={log.created_at} title={log.created_at}>{formatDateTime(log.created_at)}</time>}
    {log.failed_rounds > 0 && log.rounds > 1 && <span data-tone="danger">{log.failed_rounds} 轮异常</span>}
    {log.failed_tools && <span data-tone="danger">有操作失败</span>}
  </span>;
}

function SessionRow({ log, inDirectory }: { log: SessionLog; inDirectory?: boolean }) {
  return <span className="log-row">
    <span className="log-copy">
      {inDirectory && <Activity log={log} showDate />}
      <strong title={subject(log)}>{subject(log)}</strong>
      {inDirectory && <span className="log-source">
        <span>{log.project_name || log.project_id}</span> / <span>#{log.channel_name || log.channel_id}</span>
      </span>}
      <span className="log-metrics">
        <span>{[!log.native && "无原生标识", log.model || log.provider_id].filter(Boolean).join(" · ")}</span>
        <span>{log.rounds} 轮 · {tokens(log)}</span>
      </span>
    </span>
    {!inDirectory && <span className="log-end">
      <Activity log={log} />
      <time dateTime={log.created_at} title={formatDateTime(log.created_at)}>{formatShortDateTime(log.created_at)}</time>
    </span>}
  </span>;
}

export function SessionDirectory({ items, members, selected, onPick }: {
  items: SessionLog[]; members: Map<string, string>; selected?: string; onPick: (log: SessionLog) => void;
}) {
  const groups = new Map<string, SessionLog[]>();
  for (const item of items) {
    const group = groups.get(item.member_id) ?? [];
    group.push(item);
    groups.set(item.member_id, group);
  }
  return <>{[...groups].map(([member, logs]) => {
    const name = members.get(member) || "成员不可见";
    return <div className="log-member" key={member}>
      <h4><Avatar id={member} size={22} />{name}</h4>
      <PickList items={logs} selected={selected} onPick={onPick} empty="没有运行记录。"
        itemLabel={item => [runStates[item.state] ?? "状态未知", formatDateTime(item.created_at), subject(item), name,
          item.project_name || item.project_id, item.channel_name || item.channel_id, item.rounds + " 轮", tokens(item),
          item.model || item.provider_id, item.rounds > 1 && item.failed_rounds > 0 && item.failed_rounds + " 轮异常",
          item.failed_tools && "有操作失败"].filter(Boolean).join(" · ")}
        render={item => <SessionRow log={item} inDirectory />} />
    </div>;
  })}</>;
}

type LogProps = { log: SessionLog; context: PanelContext; selected?: string; onSelect?: (item: SessionLog) => void };

function RoundList({ log, context, selected, onSelect }: LogProps) {
  const grouped = log.rounds > 1;
  const anchor = log.project_id && log.channel_id && log.session_id && log.first_run_id;
  const rounds = usePage<SessionLog>(context, grouped && anchor ? query(sessionLogsPath, {
    project_id: log.project_id, channel_id: log.channel_id, session_id: log.session_id, anchor_run_id: log.first_run_id, limit: "10",
  }) : "", undefined, true, "更早的轮次");
  if (grouped && !anchor) return <p role="alert">缺少会话或首轮标识，无法核对轮次。</p>;
  const items = grouped ? rounds.data?.items : [log];
  if (items?.some(item => !item.id || item.project_id !== log.project_id || item.channel_id !== log.channel_id ||
      item.member_id !== log.member_id || item.session_id !== log.session_id || item.rounds !== 1)) {
    return <div role="alert">轮次与当前会话不符。
      {grouped && <button type="button" className="button-link" onClick={rounds.retry} disabled={rounds.loading}>重新读取会话轮次</button>}
      {rounds.before && <button type="button" onClick={rounds.first}>回到第一页</button>}
    </div>;
  }
  if (!items && rounds.before && rounds.error) return <>
    <Data {...rounds} label="会话轮次">{null}</Data>
    {rounds.controls}
  </>;
  return <Data {...rounds} data={items} label="会话轮次">
    <ol className="log-rounds" aria-label="会话轮次">
      {items?.map(item => {
        const { project_id, channel_id } = item;
        const jump = (message_id: string | undefined, text: string) => message_id && channel_id && context.onMessageJump &&
          <button type="button" className="button-link" onClick={() => context.onMessageJump?.({ project_id, channel_id, message_id })}>{text}</button>;
        const row = <>
          <span className="log-copy">
            <strong>{item.preview || subject(item)}</strong>
            <span className="log-metrics">
              {onSelect ? <time dateTime={item.created_at}>{formatDateTime(item.created_at)}</time> : <LogTime value={item.created_at} />}
              <span>{tokens(item)}</span>
            </span>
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

export function SessionOverview(props: LogProps & { current?: AgentRun }) {
  const { log, selected, current } = props;
  const same = log.rounds === 1 && current?.id === log.id;
  const start = log.started_at || log.created_at;
  const repeated = same && current.state === log.state;
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLElement>(null);
  return <div className="log-overview">
    <h3>{subject(log)}</h3>
    <p>{log.project_name || log.project_id} / #{log.channel_name || log.channel_id} · {log.provider_id || "未报告服务商"} · {log.native ? "原生会话" : "无原生标识"}</p>
    {(!same || start !== current.created_at) && <p className="log-metrics">
      <span>{same ? "会话开始于" : "开始于"} <LogTime value={start} /></span>
      {log.rounds > 1 && <span>最近运行 <LogTime value={log.created_at} /></span>}
    </p>}
    <div className="log-totals">
      <strong>{log.rounds} 轮</strong>
      <span>{tokens(log)}</span>
      {(!repeated || log.failed_tools) && <span className="log-latest">
        {!repeated && <span>{log.rounds > 1 ? "最近一轮" : "列表记录"}</span>}
        <Activity log={log} hideState={repeated} />
      </span>}
    </div>
    {!!(log.usage?.calls || log.usage?.aggregates) && <details>
      <summary>运行用量与费用<CostLimits totals={log.usage} /></summary>
      {!!log.incomplete_usage_runs && <p>{log.incomplete_usage_runs} 轮用量不完整，仅统计已记录的消耗。</p>}
      <UsageSummary totals={log.usage} showTotal={false} />
    </details>}
    {log.rounds > 1 && <details open={open}>
      <summary ref={trigger} onClick={event => {
        event.preventDefault();
        setOpen(current => !current);
      }}>切换轮次{selected !== log.id && " · 正在查看历史轮次"}</summary>
      {open && <RoundList {...props} onSelect={item => {
        props.onSelect?.(item);
        setOpen(false);
        trigger.current?.focus({ preventScroll: true });
      }} />}
    </details>}
  </div>;
}

function SidebarLog({ log, context }: LogProps) {
  const [open, setOpen] = useState(false);
  return <details className="log-entry" open={open}>
    <summary onClick={event => { event.preventDefault(); setOpen(current => !current); }}><SessionRow log={log} /></summary>
    {open && <RoundList context={context} log={log} />}
  </details>;
}

export function SidebarLogs({ context, sessionID, memberID }: { context: PanelContext; sessionID: string; memberID: string }) {
  const logs = usePage<SessionLog>(context, query(sessionLogsPath, { ...context.scope, session_id: sessionID, limit: "5" }), undefined, true, "更早的会话");
  const mismatch = logs.data?.items.some(log => !log.id || log.session_id !== sessionID || log.member_id !== memberID ||
    log.channel_id !== context.scope?.channel_id || log.project_id !== context.scope?.project_id);
  return <section className="session-logs" aria-label="会话日志">
    <h4>会话日志</h4>
    <Data {...logs} label="会话日志" data={mismatch ? undefined : logs.data} error={mismatch ? "返回的日志与当前会话不符。" : logs.error}>
      {logs.data?.items.map(log => <SidebarLog key={log.first_run_id} context={context} log={log} />)}
      {!logs.data?.items.length && <p className="session-note">暂无运行记录。</p>}
      {logs.controls}
    </Data>
    {logs.before && (mismatch || (!logs.data && logs.error)) && <button type="button" onClick={logs.first}>回到第一页</button>}
  </section>;
}
