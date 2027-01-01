import { t } from "../../i18n/ops";
import { byLocale } from "../../i18n";
import { useId, useLayoutEffect, useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { memberLabels } from "../../memberLabels";
import { Disclosure } from "../../ui/Accordion";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { exactTokens, formatDateTime, formatShortDateTime, formatTokens, statusTone, tokenHint } from "../../ui/format";
import { Progress } from "../../ui/Progress";
import { TokenBudget, TokenDistribution } from "../../ui/TokenBudget";
import { Data } from "../../ui/ReadState";
import { TechnicalFacts, TimeHint } from "../../ui/RecordDisplay";
import type { CompactionRecord, Scope, Session, SessionContext, SessionWindow } from "../../api/types";
import { totalTokens, type UsageReport, type UsageRow } from "../../api/usage";
import { CostLimits, count, tokenParts, UsageRecords, UsageSummary } from "../usage/UsageFacts";
import { channelPath, id, query, usePage, useRead, type PanelContext, type Write } from "./shared";
import { SidebarLogs } from "./SessionLogs";
import "./sessions.css";

const compactionStates = {
  get idle() { return t("未请求"); },
  get requested() { return t("已请求，等待回执"); },
  get completed() { return t("已完成"); },
  get failed() { return t("失败"); },
  get replaced() { return t("已建立替代会话"); },
};
const triggers = { get manual() { return t("手动"); }, get automatic() { return t("自动"); } };
const modes = { get native() { return t("原生压缩"); }, get structured() { return t("结构化摘要"); } };
const basis = { get sampled() { return t("实测"); }, get estimated() { return t("估算"); } };
const ratio = byLocale(locale => new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 }));

function reading(value?: number) {
  return value !== undefined && Number.isSafeInteger(value) && value >= 0 ? value : undefined;
}

function WindowMeter({ data, loading, error, retry }: {
  data?: SessionContext; loading: boolean; error?: string; retry: () => void;
}) {
  const sample = data?.window;
  const used = reading(sample?.latest_tokens);
  const limit = reading(sample?.window_tokens) || undefined;
  const peak = reading(sample?.peak_tokens);
  const percentage = used !== undefined && limit !== undefined ? ratio().format(used / limit) : undefined;
  const over = used !== undefined && limit !== undefined && used > limit;
  return <section className="session-window" aria-label={t("上下文占用")} aria-busy={loading}>
    <TokenBudget title={<h4>{t("上下文占用")}</h4>} subtitle={sample && <span data-basis={sample.basis}>{basis[sample.basis] ?? t("依据未知")}</span>}
      summary={sample ? { value: formatTokens(used), suffix: t("/ {0} Token", formatTokens(limit)), tokens: [used, limit], percent: percentage } : null}>
      <Data label={t("会话上下文")} data={data} loading={loading} error={error} retry={retry}>
        {sample ? <>
          {percentage && <Progress role="meter" aria-label={t("上下文占用")} value={used} max={limit} size="lg" tone={over ? "danger" : "default"}
            showValue={false} valueText={t("{0} / {1} Token，{2}", exactTokens(used), exactTokens(limit), percentage)} />}
          {over && <span className="session-over" {...tokenHint(used - limit)}>{t("超出窗口 {0} Token", formatTokens(used - limit))}</span>}
          <div className="session-capacity" {...tokenHint(peak)}>{t("本轮峰值 {0}", formatTokens(peak))}</div>
          <div className="session-sample">
            <span>{sample.model || t("模型未知")}</span>
            <TimeHint at={sample.observed_at} short className="session-time" empty={t("时间未检测")} fallbackAsText />
          </div>
        </> : <EmptyState compact announce={false} variant="no-results" className="session-note" title={t("暂无可核对的上下文回执")} />}
      </Data>
    </TokenBudget>
  </section>;
}

function SampleTime({ sample, shared }: { sample: SessionWindow; shared?: boolean }) {
  return <small className="measurement-time">
    {shared && t("两次采样均为")}{basis[sample.basis] ?? t("依据未知")} <TimeHint at={sample.observed_at} className="session-time" empty={t("时间未检测")} fallbackAsText />
  </small>;
}

function Measurement({ label, sample }: { label: string; sample?: SessionWindow }) {
  return <div>
    <dt>{t("{0} Token", label)}</dt>
    <dd {...tokenHint(sample?.latest_tokens)}>{formatTokens(sample?.latest_tokens)}</dd>
    {sample && <dd><SampleTime sample={sample} /></dd>}
  </div>;
}

function CompactionReadings({ entry }: { entry: CompactionRecord }) {
  const { before, first_after: after } = entry;
  const completed = entry.state === "completed" && !entry.unknown;
  if (!before && !(completed && after)) return null;
  const shared = completed && before && after && basis[before.basis] && before.basis === after.basis &&
    before.observed_at === after.observed_at && new Date(before.observed_at).getUTCFullYear() > 1;
  return <div className="compaction-readings" data-shared={shared || undefined}>
    <dl className="session-stats">
      <Measurement label={t("压缩前")} sample={before} />
      {completed && <Measurement label={t("后续首轮")} sample={after} />}
    </dl>
    {shared && <SampleTime sample={before} shared />}
  </div>;
}

function Compaction({ entry }: { entry: CompactionRecord }) {
  const stateKey = entry.unknown ? "unknown" : entry.state;
  const state = entry.unknown ? t("终态未知") : compactionStates[entry.state] ?? t("状态未知");
  const trigger = entry.trigger && triggers[entry.trigger];
  const mode = entry.mode && modes[entry.mode];
  return <li>
    <div className="session-line">
      <strong>{trigger && !mode ? t("{0}压缩", trigger) : (trigger || t("触发方式未知")) + (mode ? " " + mode : "")}</strong>
      <Badge data-state={stateKey} data-tone={statusTone(stateKey)}>{state}</Badge>
    </div>
    <div className="compaction-times">
      <span>{t("请求")} <TimeHint at={entry.requested_at} className="session-time" empty={t("时间未检测")} fallbackAsText /></span>
      {entry.native_failed_at && <span className="compaction-interruption">{t("原生压缩失败")} <TimeHint at={entry.native_failed_at}
        sameDayAs={entry.requested_at} className="session-time" empty={t("时间未检测")} fallbackAsText /></span>}
      {entry.finished_at && <span>{t("结束")} <TimeHint at={entry.finished_at} sameDayAs={entry.requested_at} className="session-time" empty={t("时间未检测")} fallbackAsText /></span>}
    </div>
    <CompactionReadings entry={entry} />
  </li>;
}

function usagePath(context: PanelContext, session: Session, limit: string) {
  return query("/api/v1/me/usage", {
    project_id: context.scope?.project_id, channel_id: context.scope?.channel_id, session_id: session.id, limit,
  });
}

function matchesUsage(items: UsageRow[], session: Session, context: PanelContext) {
  const { scope } = context;
  return !!scope?.channel_id && items.every(row => !row.direct_chat_id && row.session_id === session.id &&
    row.channel_id === scope.channel_id && row.project_id === scope.project_id);
}

function SessionRecords({ session, context, report }: { session: Session; context: PanelContext; report: UsageReport }) {
  const complete = !report.next_cursor && report.items?.length === report.totals.calls + report.totals.aggregates;
  const page = usePage<UsageRow, UsageReport>(context, complete ? "" : usagePath(context, session, "5"),
    undefined, true, t("下一页用量"), t("回到用量首页"), t("会话用量分页"));
  const items = complete ? report.items : page.data?.items;
  const mismatch = items && !matchesUsage(items, session, context);
  return <>
    <Data {...page} data={items} label={t("用量明细")}>
      {mismatch ? <p role="alert">{t("用量明细与当前会话不符。")}</p> : items?.length ?
        <UsageRecords rows={items} onMessageJump={context.onMessageJump} /> : <EmptyState compact announce={false} variant="no-results" className="session-note" title={t("此页已无记录。")} />}
    </Data>
    {page.controls}
  </>;
}

function SessionUsage({ session, context, ready }: { session: Session; context: PanelContext; ready: boolean }) {
  const [expanded, setExpanded] = useState(false);
  const path = ready ? usagePath(context, session, "1") : "";
  const { data, error, retry, loading } = useRead<UsageReport>(context, path, true);
  const total = data ? data.totals.calls + data.totals.aggregates : 0;
  const mismatch = data && !matchesUsage(data.items ?? [], session, context);
  const verified = data && !mismatch && total > 0;
  const tokens = verified ? totalTokens(data.totals) : 0;
  const parts = verified ? tokenParts(data.totals, data.totals.unknown_cache_writes) : [];
  return <section className="session-usage" aria-label={t("累计消耗")} hidden={!ready}>
    <TokenBudget title={<h4>{t("本代累计消耗")}</h4>} subtitle={verified && t("含运行与压缩用量")}
      summary={verified ? { value: formatTokens(tokens), suffix: t("Token"), tokens: [tokens] } : null}>
      {verified && <TokenDistribution parts={parts} total={tokens} />}
    </TokenBudget>
    {loading ? <p role="status" className="session-note">{t("正在读取本代用量…")}</p> :
      error || mismatch ? <AlertBanner size="sm" variant="danger"
        title={error ? t("用量读取失败：{0}", error) : t("用量明细与当前会话不符，无法核实本代消耗。")} /> :
        data && !total && <EmptyState compact announce={false} variant="no-results" className="session-note" title={t("本代会话暂无用量记录。")} />}
    {(error || mismatch) && <Button variant="secondary" type="button" onClick={retry} disabled={loading}>{t("重试读取用量")}</Button>}
    {verified && <>
      <Disclosure label={<>{t("用量构成与费用")}<CostLimits totals={data.totals} /></>}>
        <UsageSummary totals={data.totals} showTotal={false}
          breakdown={<TokenDistribution parts={parts} total={tokens} rows />} />
      </Disclosure>
    </>}
    {data && total > 0 && <Disclosure variant="plain" open={expanded} onToggle={event => setExpanded(event.currentTarget.open)}
      label={t("用量明细 {0} 条", count(total))}>
      {expanded && (mismatch ? <p className="session-note">{t("请重新读取用量后再查看明细。")}</p> :
        <SessionRecords session={session} context={context} report={data} />)}
    </Disclosure>}
  </section>;
}

function compactionNote({ compaction_state: state, compaction_error: reason }: Session) {
  if (!reason) return;
  if (state === "replaced") {
    if (reason === "压缩终态未知，已建立独立会话并保留原记录") return t("原压缩结果未知。已建立独立会话，保留原记录。");
    if (reason === "已建立独立会话并保留原记录") return t("已建立独立会话，保留原记录。");
    if (reason === "已建立独立会话并保留近期原文") return t("已建立独立会话，保留近期原文。");
    if (reason === "已建立含可回查摘要的独立会话") return t("已建立独立会话，含可回查摘要。");
  }
  if (state === "failed" && ["无法再次核验压缩授权", "原执行节点不可用", "无法建立压缩运行目录"].includes(reason)) {
    return t("压缩未启动 {0}", reason);
  }
  if (state === "failed" && (reason.includes("摘要") || reason === "压缩期间会话上下文已变化")) {
    return t("结构化摘要失败 {0}", reason);
  }
  if (state === "requested" && reason.includes("原生压缩")) return t("原生压缩待核对 {0}", reason);
  if (state === "requested" && reason.includes("结构化摘要")) return t("结构化摘要待核对 {0}", reason);
  return reason;
}

function SessionDetail({ session, target, path, context, write }: {
  session: Session; target: string; path: string; context: PanelContext; write: Write;
}) {
  const history = usePage<CompactionRecord, SessionContext>(context, path + "/context?limit=10", undefined, true,
    t("下一页历史"), t("回到历史首页"), t("压缩历史分页"));
  const mismatch = history.data && history.data.session_id !== session.id;
  const verified = mismatch ? undefined : history.data;
  const pending = session.compaction_state === "requested";
  const recovered = session.compaction_state === "replaced";
  const writable = !session.archived_at && !context.readOnly;
  const note = compactionNote(session);
  const [showHistory, setShowHistory] = useState(pending || session.compaction_state === "failed");
  const hasHistory = !!(verified?.items.length || history.before || verified?.next_cursor);
  return <article className="session-detail">
    <WindowMeter data={verified} loading={history.loading} retry={history.retry}
      error={mismatch ? t("上下文回执与当前会话不符。") : history.error} />
    <SessionUsage context={context} session={session} ready={!!verified} />
    {verified && <SidebarLogs context={context} sessionID={session.id} memberID={session.member_id} />}
    <section className="session-history" aria-label={t("压缩历史")}>
      <div className="session-line">
        <h4>{t("压缩")}{session.compaction_state !== "idle" && <> <Badge size="sm" data-tone={statusTone(session.compaction_state)}>
          {compactionStates[session.compaction_state] ?? t("状态未知")}</Badge></>}</h4>
        {writable && !pending && !recovered && <Button type="button" variant="outline" size="xs" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/compact", "POST", null, { target, action: t("请求压缩会话"), receipt: t("压缩请求已送达。") },
        )}>{t("请求压缩会话")}</Button>}
      </div>
      {note && <p className="compaction-reason" data-warning={pending || session.compaction_state === "failed"}>{note}</p>}
      {writable && pending && note && <>
        <p className="session-note">{t("须先核实原进程已退出。建立替代会话后，原记录和压缩覆盖位置会保留。")}</p>
        <Button variant="secondary" type="button" disabled={write.busy} onClick={() => void write.send<Session>(
          path + "/recover-compaction", "POST", null, {
            target, action: t("建立替代会话"), receipt: t("已建立替代会话。原记录和压缩覆盖位置已保留。"),
          },
        )}>{t("建立替代会话并继续")}</Button>
      </>}
      {hasHistory && <Disclosure variant="plain" open={showHistory} onOpenChange={setShowHistory} label={t("压缩历史")}>
        {!!verified?.items.length && <ol>{verified.items.map(entry => <Compaction key={entry.request_id} entry={entry} />)}</ol>}
        {verified && !verified.items.length && !history.loading && <EmptyState compact announce={false} variant="no-results" className="session-note" title={t("本页没有压缩记录。")} />}
        {mismatch ? history.firstControl : history.controls}
      </Disclosure>}
    </section>
    <TechnicalFacts rows={[
      [t("会话代次"), session.generation], [t("服务商 ID"), session.provider_id], [t("更新时间"), <TimeHint at={session.updated_at} className="session-time" empty={t("时间未检测")} fallbackAsText />],
      [t("采样时间"), verified?.window?.observed_at && <TimeHint at={verified.window.observed_at} className="session-time" empty={t("时间未检测")} fallbackAsText />],
      [t("成员 ID"), session.member_id], [t("会话 ID"), session.id], [t("任务 ID"), session.task_id],
      [t("上下文版本"), session.context_revision], [t("已交付到消息序号"), session.delivered_through_sequence],
      [t("压缩覆盖序号"), session.compacted_through_sequence], [t("压缩覆盖消息 ID"), session.compacted_through_message_id],
      [t("延续自"), session.resumed_from_session_id], [t("归档时间"), session.archived_at && <TimeHint at={session.archived_at} className="session-time" empty={t("时间未检测")} fallbackAsText />],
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
  const option = useRef<HTMLButtonElement>(null);
  const pickerId = useId();
  const [visible, setVisible] = useState<string>();
  const open = choosing && items.length > 1;
  const compact = open && visible === current.id;
  const labels = memberLabels(context.members);
  const names = new Map(context.members.map(member => [member.id, [member.name?.trim() || t("未命名成员"),
    labels.get(member.id)?.suffix].filter(Boolean).join(" ")]));
  useLayoutEffect(() => {
    const node = option.current;
    if (!open || !node) {
      setVisible(undefined);
      setChoosing(false);
      return;
    }
    if (typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      if (option.current !== node) return;
      setVisible(entry.isIntersecting && entry.intersectionRatio === 1 ? current.id : undefined);
    }, { threshold: 1 });
    observer.observe(node);
    return () => observer.disconnect();
  }, [open, current.id]);
  function purposeOf(item: Session) {
    return item.task_id ? context.sessionTasks?.get(item.task_id)?.title || t("任务会话") : t("频道聊天");
  }
  function identity(item: Session) {
    const name = names.get(item.member_id) || t("成员不可见");
    const purpose = purposeOf(item);
    return <>
      <span aria-hidden="true"><Avatar id={item.member_id} size={28} /></span>
      <span className="session-identity">
        <strong>{name}<small>{item.provider_id}</small></strong>
        <span>{purpose}</span>
      </span>
    </>;
  }
  function closePicker() {
    setChoosing(false);
    trigger.current?.focus({ preventScroll: true });
  }
  const description = [names.get(current.member_id) || t("成员不可见"), current.provider_id, purposeOf(current),
    t("第 {0} 代", current.generation), current.archived_at && t("已归档")].filter(Boolean).join(" ");
  const heading = <>
    {compact ? <span className="session-hide">{t("收起会话列表")}</span> : <>
      {identity(current)}
      <small className="session-generation">{t("第 {0} 代", current.generation)}{current.archived_at && <span>{t("已归档")}</span>}</small>
    </>}
    {items.length > 1 && <Icon name="down" size={15} />}
  </>;
  return <>
    <div className="session-switch" onKeyDown={event => {
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || items.length < 2) return;
      if (open && event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        closePicker();
      } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        event.stopPropagation();
        if (!open) {
          setChoosing(true);
          requestAnimationFrame(() => option.current?.focus());
        } else {
          const choices = [...event.currentTarget.querySelectorAll<HTMLButtonElement>(".session-options button")];
          const index = choices.indexOf(event.target as HTMLButtonElement);
          const next = index < 0 ? option.current : choices[index + (event.key === "ArrowDown" ? 1 : -1)];
          next?.focus();
        }
      }
    }}>
      {items.length > 1 ? <button ref={trigger} type="button" className="session-current" aria-expanded={open}
        aria-controls={open ? pickerId : undefined}
        aria-label={t("{0}，当前 {1}", open ? t("收起会话列表") : t("切换会话"), description)}
        onClick={() => setChoosing(!choosing)}>{heading}</button> : <div className="session-current">{heading}</div>}
      {open && <div className="session-options" id={pickerId} role="group" aria-label={t("选择会话")}>
        {items.map(item => <button key={item.id} type="button" aria-pressed={current.id === item.id}
          ref={current.id === item.id ? option : undefined}
          aria-description={t("更新于 {0}", formatDateTime(item.updated_at))}
          onClick={() => { setSelected(item.id); closePicker(); }}>
          {identity(item)}
          <small className="session-generation">{t("第 {0} 代", item.generation)}{item.archived_at && <span>{t("已归档")}</span>}
            <time dateTime={item.updated_at}>{formatShortDateTime(item.updated_at, t("时间未知"))}</time>
          </small>
          <span className="session-check" aria-hidden="true">{current.id === item.id && <Icon name="check" size={14} />}</span>
        </button>)}
      </div>}
    </div>
    <SessionDetail key={current.id} session={current} target={description} context={context}
      path={path + "/" + id(current.id)} write={write} />
  </>;
}

export function Sessions({ context, write }: { context: PanelContext; write: Write }) {
  const path = channelPath(context.scope as Scope) + "/sessions";
  const sessions = usePage<Session>(context, path, undefined, false, t("下一页会话"), t("回到会话首页"), t("会话列表分页"));
  const page = useRef<HTMLDivElement>(null);
  const previous = useRef(sessions.before);
  useLayoutEffect(() => {
    if (previous.current === sessions.before) return;
    previous.current = sessions.before;
    const target = page.current?.querySelector<HTMLButtonElement>("button.session-current") ?? page.current;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: "start" });
  }, [sessions.before]);
  const items = [...(sessions.data?.items ?? [])].sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at));
  return <div className="session-page" ref={page} tabIndex={-1} role="group" aria-label={t("当前页会话")}>
    <Data {...sessions} label={t("会话列表")}>
      {items.length ? <SessionPage key={sessions.before} context={context}
        write={{ ...write, busy: write.busy || sessions.loading }} path={path} items={items} /> :
        <EmptyState compact align="center" announce={false}
          title={sessions.before || sessions.data?.next_cursor ? t("本页暂无会话。") : t("当前频道没有会话。")} />}
    </Data>
    {sessions.controls}
  </div>;
}
