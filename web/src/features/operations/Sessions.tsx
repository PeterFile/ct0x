import { useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import type { CompactionRecord, Scope, Session, SessionContext, SessionWindow } from "../../api/types";
import { totalTokens, type UsageReport, type UsageRow } from "../../api/usage";
import { count, UsageRecords, UsageSummary } from "../usage/UsageFacts";
import { badgeTone, channelPath, Data, id, query, TechnicalFacts, timestamp, usePage, useRead, type PanelContext, type Write } from "./shared";
import { SidebarLogs } from "./SessionLogs";
import "./sessions.css";

const compactionStates = { idle: "未请求", requested: "已请求，等待回执", completed: "已完成", failed: "失败", replaced: "已建立替代会话" };
const triggers = { manual: "手动压缩", automatic: "自动压缩" };
const modes = { native: "原生压缩", structured: "结构化摘要" };
const basis = { sampled: "实测", estimated: "估算" };
const ratio = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 });

function amount(tokens?: number) {
  return tokens?.toLocaleString("zh-CN") ?? "未知";
}

function WindowMeter({ sample }: { sample?: SessionWindow }) {
  return <section className="session-window" aria-label="上下文占用">
    <div className="session-line">
      <h4>上下文占用</h4>
      {sample && <small className="ui-badge session-source" data-tone={sample.basis === "sampled" ? "brand" : "warning"}>{basis[sample.basis]}</small>}
      {sample?.latest_tokens != null && <strong>{ratio.format(sample.latest_tokens / sample.window_tokens)}</strong>}
    </div>
    {sample ? <>
      {sample.latest_tokens != null && <meter aria-label="上下文占用" value={sample.latest_tokens} max={sample.window_tokens} />}
      <div className="session-capacity">
        <span>{amount(sample.latest_tokens)} / {amount(sample.window_tokens)} Token</span>
        {sample.peak_tokens != null && <span>峰值 {amount(sample.peak_tokens)}</span>}
      </div>
      <p className="session-note" title={`${sample.model} · ${formatDateTime(sample.observed_at)}`}>{sample.model}</p>
    </> : <p className="session-note">暂无可核对的上下文回执</p>}
  </section>;
}

function Measurement({ label, sample }: { label: string; sample?: SessionWindow }) {
  return <div>
    <dt>{label}</dt>
    <dd>{amount(sample?.latest_tokens)}</dd>
    {sample && <small>{basis[sample.basis]} · {timestamp(sample.observed_at)}</small>}
  </div>;
}

function Compaction({ entry }: { entry: CompactionRecord }) {
  const stateKey = entry.unknown ? "unknown" : entry.state;
  const state = entry.unknown ? "终态未知" : compactionStates[entry.state];
  return <li>
    <div className="session-line">
      <strong>{entry.trigger ? triggers[entry.trigger] : "触发方式未知"}</strong>
      {entry.mode && <small>{modes[entry.mode]}</small>}
      <span className="ui-badge" data-state={stateKey} data-tone={badgeTone(stateKey)}>{state}</span>
    </div>
    <p className="session-note">请求于 {timestamp(entry.requested_at)}</p>
    {entry.native_failed_at && <p className="session-note">原生压缩失败 · {timestamp(entry.native_failed_at)}</p>}
    {entry.finished_at && <p className="session-note">结束于 {timestamp(entry.finished_at)}</p>}
    {(entry.before || entry.first_after) && <dl className="session-stats">
      <Measurement label="压缩前 Token" sample={entry.before} />
      {entry.state === "completed" && <Measurement label="后续首轮 Token" sample={entry.first_after} />}
    </dl>}
  </li>;
}

function usagePath(context: PanelContext, session: Session, limit: string) {
  return query("/api/v1/me/usage", {
    project_id: context.scope?.project_id, channel_id: context.scope?.channel_id, session_id: session.id, limit,
  });
}

function SessionRecords({ session, context, report }: { session: Session; context: PanelContext; report: UsageReport }) {
  const complete = !report.next_cursor && report.items?.length === report.totals.calls + report.totals.aggregates;
  const page = usePage<UsageRow, UsageReport>(context, complete ? "" : usagePath(context, session, "5"),
    undefined, true, "下一页用量", "回到用量首页");
  const items = complete ? report.items : page.data?.items;
  const mismatch = items?.some(row => row.session_id !== session.id ||
    row.channel_id !== context.scope?.channel_id || row.project_id !== context.scope.project_id);
  return <>
    <Data {...page} data={items} label="用量明细">
      {mismatch ? <p role="alert">用量明细与当前会话不符。</p> : items?.length ?
        <UsageRecords rows={items} onMessageJump={context.onMessageJump} /> : <p className="session-note">此页已无记录。</p>}
    </Data>
    {page.controls}
  </>;
}

function SessionUsage({ session, context, ready }: { session: Session; context: PanelContext; ready: boolean }) {
  const [expanded, setExpanded] = useState(false);
  const path = ready ? usagePath(context, session, "1") : "";
  const { data, error, retry } = useRead<UsageReport>(context, path, true);
  const total = data ? data.totals.calls + data.totals.aggregates : 0;
  return <section className="session-usage" aria-label="累计消耗" hidden={!ready}>
    <div className="session-line">
      <h4>本代累计消耗</h4>
      {data && total > 0 && <span className="session-total"><strong>{count(totalTokens(data.totals))}</strong> Token</span>}
    </div>
    <Data data={data} error={error}>
      {data && !total && <p className="session-note">本代会话暂无用量记录。</p>}
    </Data>
    {error && <button type="button" onClick={retry}>重试读取用量</button>}
    {data && total > 0 && <p className="session-note">含运行与压缩用量</p>}
    <details hidden={!total}>
      <summary>用量构成与费用</summary>
      {data && <UsageSummary totals={data.totals} showTotal={false} />}
    </details>
    {data && total > 0 && <details open={expanded} onToggle={event => setExpanded(event.currentTarget.open)}>
      <summary>用量明细 · {count(total)} 条</summary>
      {expanded && <SessionRecords session={session} context={context} report={data} />}
    </details>}
  </section>;
}

function SessionDetail({ session, path, context, write }: { session: Session; path: string; context: PanelContext; write: Write }) {
  const history = usePage<CompactionRecord, SessionContext>(context, path + "/context?limit=10", undefined, true);
  const pending = session.compaction_state === "requested";
  const recovered = session.compaction_state === "replaced";
  const [showHistory, setShowHistory] = useState(pending || session.compaction_state === "failed");
  return <article className="session-detail">
    <Data {...history} label="会话上下文">
      <WindowMeter sample={history.data?.window} />
    </Data>
    <SessionUsage context={context} session={session} ready={history.data?.session_id === session.id} />
    {history.data?.session_id === session.id && <SidebarLogs context={context} sessionID={session.id} />}
    <section className="session-history" aria-label="压缩历史">
      <div className="session-line">
        <h4>压缩</h4>
        {session.compaction_state !== "idle" && <small data-tone={badgeTone(session.compaction_state)}>{compactionStates[session.compaction_state]}</small>}
        {!session.archived_at && !pending && !recovered && <button type="button" className="session-compact-button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/compact", "POST", null, "压缩请求已送达。",
        )}>请求压缩会话</button>}
      </div>
      {session.compaction_error && <p className="session-note">{session.compaction_error}</p>}
      {!session.archived_at && pending && session.compaction_error && <button type="button" disabled={write.busy} onClick={() => void write.send<Session>(
        path + "/recover-compaction", "POST", null, "已建立替代会话。可继续执行，原记录与覆盖锚点已保留。",
      )}>建立替代会话并继续</button>}
      <details hidden={!history.data?.items.length && !history.before} open={showHistory}
        onToggle={event => setShowHistory(event.currentTarget.open)}>
        <summary>压缩历史</summary>
        <ol>{history.data?.items.map(entry => <Compaction key={entry.request_id} entry={entry} />)}</ol>
        {history.controls}
      </details>
    </section>
    <TechnicalFacts rows={[
      ["会话代次", session.generation], ["更新时间", timestamp(session.updated_at)],
      ["采样时间", timestamp(history.data?.window?.observed_at)], ["本轮峰值", history.data?.window && history.data.window.peak_tokens == null ? "未知" : undefined],
      ["成员 ID", session.member_id], ["会话 ID", session.id], ["任务 ID", session.task_id],
      ["上下文版本", session.context_revision], ["已交付到消息序号", session.delivered_through_sequence],
      ["压缩覆盖序号", session.compacted_through_sequence], ["压缩覆盖消息 ID", session.compacted_through_message_id],
      ["延续自", session.resumed_from_session_id], ["归档时间", timestamp(session.archived_at)],
    ]} />
  </article>;
}

function SessionPage({ context, write, path, items }: {
  context: PanelContext; write: Write; path: string; items: Session[];
}) {
  const [selected, setSelected] = useState(items[0].id);
  const current = items.find(item => item.id === selected) ?? items[0];
  const [choosing, setChoosing] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const names = new Map(context.members.map(member => [member.id, member.name]));
  function purposeOf(item: Session) {
    return item.task_id ? context.sessionTasks?.get(item.task_id)?.title || "任务会话" : "频道聊天";
  }
  function identity(item: Session) {
    const name = names.get(item.member_id) || "成员不可见";
    const purpose = purposeOf(item);
    return <>
      <Avatar id={item.member_id} size={30} />
      <span className="session-identity">
        <strong>{name}<small>{item.provider_id}</small></strong>
        <span title={purpose}>{purpose}</span>
      </span>
    </>;
  }
  function closePicker() {
    setChoosing(false);
    trigger.current?.focus({ preventScroll: true });
  }
  const heading = <>
    {identity(current)}
    {current.archived_at && <small>已归档</small>}
    {items.length > 1 && <Icon name="down" size={15} />}
  </>;
  return <>
    <div className="session-switch" onKeyDown={event => {
      if (choosing && event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        closePicker();
      }
    }}>
      {items.length > 1 ? <button ref={trigger} type="button" className="session-current" aria-expanded={choosing}
        aria-label={`切换会话，当前 ${names.get(current.member_id) || "成员不可见"} · ${purposeOf(current)} · 第 ${current.generation} 代`}
        onClick={() => setChoosing(!choosing)}>{heading}</button> : <div className="session-current">{heading}</div>}
      {choosing && items.length > 1 && <div className="session-options" role="group" aria-label="选择会话">
        {items.map(item => <button key={item.id} type="button" aria-pressed={current.id === item.id}
          onClick={() => { setSelected(item.id); closePicker(); }}>
          {identity(item)}
          <small>{item.archived_at && "已归档 · "}第 {item.generation} 代<time dateTime={item.updated_at} title={formatDateTime(item.updated_at)}>{formatShortDateTime(item.updated_at)}</time></small>
          {current.id === item.id && <Icon name="check" size={14} />}
        </button>)}
      </div>}
    </div>
    <SessionDetail key={current.id} session={current} context={context} path={path + "/" + id(current.id)} write={write} />
  </>;
}

export function Sessions({ context, write }: { context: PanelContext; write: Write }) {
  const path = channelPath(context.scope as Scope) + "/sessions";
  const sessions = usePage<Session>(context, path);
  const items = [...(sessions.data?.items ?? [])].sort((a, b) => b.updated_at.localeCompare(a.updated_at));
  return <Data {...sessions} label="会话列表">
    {items.length ? <SessionPage key={sessions.before} context={context} write={write} path={path} items={items} /> :
      <p className="ops-empty"><Icon name="sessions" size={30} />当前频道没有会话。</p>}
    {sessions.controls}
  </Data>;
}
