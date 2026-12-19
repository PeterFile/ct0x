import { useState } from "react";
import { Avatar } from "../../Avatar";
import { Icon } from "../../Icon";
import type { CompactionRecord, Scope, Session, SessionContext, SessionWindow } from "../../api/types";
import type { UsageReport, UsageRow } from "../../api/usage";
import { count, UsageRecords, UsageSummary } from "../usage/UsageFacts";
import { badgeTone, channelPath, Data, id, query, TechnicalFacts, timestamp, usePage, type PanelContext, type Write } from "./shared";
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
      <dl className="session-stats">
        <div><dt>当前 Token</dt><dd>{amount(sample.latest_tokens)}</dd></div>
        <div><dt>本轮峰值</dt><dd>{amount(sample.peak_tokens)}</dd></div>
        <div><dt>窗口上限</dt><dd>{amount(sample.window_tokens)}</dd></div>
      </dl>
      <p className="session-note">{sample.model} · {timestamp(sample.observed_at)}</p>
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

function SessionUsage({ session, context, ready }: { session: Session; context: PanelContext; ready: boolean }) {
  const [retry, setRetry] = useState(0);
  const path = ready ? query("/api/v1/me/usage", {
    project_id: context.scope?.project_id, channel_id: context.scope?.channel_id, session_id: session.id, limit: "5",
  }) : "";
  const { data, error, controls } = usePage<UsageRow, UsageReport>({ ...context, revision: context.revision + retry }, path, undefined, true);
  const total = data ? data.totals.calls + data.totals.aggregates : 0;
  return <section className="session-usage" aria-label="累计消耗" hidden={!ready}>
    <div className="session-line">
      <h4>累计消耗</h4>
      <small>仅第 {session.generation} 代 · 含本代压缩用量</small>
    </div>
    <Data data={data} error={error}>
      {data && (total ? <UsageSummary totals={data.totals} /> :
        <p className="session-note">本代会话暂无用量记录。</p>)}
    </Data>
    {error && <button type="button" onClick={() => setRetry(retry + 1)}>重试读取用量</button>}
    <details hidden={!total}>
      <summary>用量明细 · {count(total)} 条</summary>
      {data && <UsageRecords rows={data.items} onMessageJump={context.onMessageJump} />}
      {data && !data.items.length && <p className="session-note">此页已无记录。</p>}
      {controls}
    </details>
  </section>;
}

function SessionDetail({ session, path, context, write }: { session: Session; path: string; context: PanelContext; write: Write }) {
  const history = usePage<CompactionRecord, SessionContext>(context, path + "/context?limit=10", undefined, true);
  const pending = session.compaction_state === "requested";
  const recovered = session.compaction_state === "replaced";
  return <article className="session-detail">
    <div className="session-line session-head">
      <Avatar id={session.member_id} size={24} />
      <h3>{context.members.find(m => m.id === session.member_id)?.name || "成员不可见"}</h3>
      <small>{session.provider_id} · {session.task_id ? "任务" : "聊天"} · 第 {session.generation} 代</small>
    </div>
    <Data {...history}>
      <WindowMeter sample={history.data?.window} />
    </Data>
    <SessionUsage context={context} session={session} ready={history.data?.session_id === session.id} />
    <section className="session-history" aria-label="压缩历史">
      <div className="session-line">
        <h4>压缩历史</h4>
        {!session.archived_at && !pending && !recovered && <button type="button" className="session-compact-button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/compact", "POST", null, "压缩请求已送达。",
        )}>请求压缩会话</button>}
      </div>
      {session.compaction_error && <p className="session-note">{session.compaction_error}</p>}
      {!session.archived_at && pending && session.compaction_error && <button type="button" disabled={write.busy} onClick={() => void write.send<Session>(
        path + "/recover-compaction", "POST", null, "已建立替代会话。可继续执行，原记录与覆盖锚点已保留。",
      )}>建立替代会话并继续</button>}
      {history.data && (history.data.items.length ? <ol>
        {history.data.items.map(entry => <Compaction key={entry.request_id} entry={entry} />)}
      </ol> : <p className="session-note">{session.compaction_state === "idle" ? "暂无压缩记录" : compactionStates[session.compaction_state]}</p>)}
      {history.controls}
    </section>
    <TechnicalFacts rows={[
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
  const names = new Map(context.members.map(member => [member.id, member.name]));
  return <>
    {items.length > 1 && <label className="session-select">
      <span className="sr-only">选择会话</span>
      <select value={current.id} onChange={event => setSelected(event.target.value)}>
        {items.map(item => <option key={item.id} value={item.id}>
          {names.get(item.member_id) || "成员不可见"} · {item.task_id ? "任务 " + item.task_id.slice(0, 8) : "聊天"} · 第 {item.generation} 代 · {item.id.slice(0, 8)}
        </option>)}
      </select>
    </label>}
    <SessionDetail key={current.id} session={current} context={context} path={path + "/" + id(current.id)} write={write} />
  </>;
}

export function Sessions({ context, write }: { context: PanelContext; write: Write }) {
  const path = channelPath(context.scope as Scope) + "/sessions";
  const sessions = usePage<Session>(context, path);
  const items = [...(sessions.data?.items ?? [])].sort((a, b) => b.updated_at.localeCompare(a.updated_at));
  return <Data {...sessions}>
    {items.length ? <SessionPage key={sessions.before} context={context} write={write} path={path} items={items} /> :
      <p className="ops-empty"><Icon name="sessions" size={30} />当前频道没有会话。</p>}
    {sessions.controls}
  </Data>;
}
