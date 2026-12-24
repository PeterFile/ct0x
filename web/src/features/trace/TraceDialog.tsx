import { createElement, type RefObject, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Avatar } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import { request } from "../../api/client";
import type { AgentRun } from "../../api/types";
import { RunFiles, useRunFiles } from "../changes/RunFiles";
import { RunMessageLinks } from "../operations/RunMessageLinks";
import { id, type PanelContext, useRead } from "../operations/shared";
import { hasRelations, matchesRun, measuredRun, type RunTrace } from "./models";
import { collaborationTrace, duration, runTrace, type TraceStepIcon } from "./trace";
import { TraceUsage } from "./TraceUsage";
import "./trace.css";

type Row = ReturnType<typeof runTrace>["rows"][number];

const stepIcons: Record<TraceStepIcon, IconName> = {
  thinking: "brain",
  text: "thread",
  wait: "journal",
  handoff: "reconcile",
  run: "members",
  result: "stop",
  read: "file",
  write: "write",
  edit: "edit",
  command: "terminal",
  connector: "providers",
  tool: "settings",
};
const ticks = [0, 0.25, 0.5, 0.75, 1];

function rowTime(row: Row) {
  if (row.elapsed !== undefined) return duration(row.elapsed);
  if (row.point && row.end !== undefined) return "仅记录时刻";
  return "耗时未知";
}

function roundLabel(label: string, ordinal?: string) {
  return ordinal && label.endsWith(ordinal) ?
    <><span>{label.slice(0, -ordinal.length)}</span><span className="trace-ordinal">{ordinal}</span></> : label;
}

function stepBadge(step: Row) {
  if (step.kind === "result") return;
  if (step.targets) return step.state;
  if (step.failed) return "失败";
  if (step.state === "结果待核对") return "待核对";
  if (step.state === "进行中" || step.state === "等待执行" || step.state === "未见开始") return step.state;
}

function traceStateTone(state: string, failed?: boolean) {
  if (failed || state.includes("失败") || state.includes("终止") || state.includes("受阻")) return "danger";
  if (state.includes("待核对") || state.includes("等待") || state.includes("暂停") || state.includes("未知") || state.startsWith("未见")) return "warning";
  if (state.includes("进行中") || state.includes("运行") || state.includes("启动")) return "brand";
  if (state.includes("成功") || state.includes("完成")) return "success";
  return "neutral";
}

function Playback({ span, timeline }: { span: number; timeline: RefObject<HTMLOListElement | null> }) {
  const [position, setPosition] = useState(span);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(1);
  const reason = useId();
  const cursor = Math.round(position);
  const reading = span ? duration(cursor) : "时间不足";
  useEffect(() => {
    if (!playing) return;
    let previous = performance.now();
    const timer = window.setInterval(() => {
      const now = performance.now();
      const delta = (now - previous) * speed;
      previous = now;
      setPosition(value => Math.min(span, value + delta));
    }, 100);
    return () => window.clearInterval(timer);
  }, [playing, speed, span]);
  useLayoutEffect(() => {
    const rows = timeline.current;
    if (position >= span && playing) setPlaying(false);
    if (!rows) return;
    rows.style.setProperty("--playhead", cursor < span ? cursor / span * 100 + "%" : "100%");
    rows.toggleAttribute("data-replaying", cursor < span);
    rows.toggleAttribute("data-playing", playing && cursor > 0 && cursor < span);
  }, [cursor, playing, position, span, timeline]);

  function seek(ms: number) {
    setPlaying(false);
    setPosition(ms);
  }

  return <footer className="trace-playback" role="group" aria-label="时间轴回放" aria-describedby={span ? undefined : reason}>
    <button type="button" className="button-secondary" disabled={!span} onClick={() => {
      if (position >= span) setPosition(0);
      setPlaying(!playing);
    }}>{playing ? "暂停" : "回放"}</button>
    <button type="button" className="button-ghost" disabled={!span} aria-label="回到起点" onClick={() => seek(0)}>
      <Icon name="back" size={16} />
    </button>
    <select aria-label="回放速度" value={speed} disabled={!span} onChange={event => setSpeed(Number(event.target.value))}>
      {[0.5, 1, 2, 4].map(option => <option key={option} value={option}>{option}×</option>)}
    </select>
    <input type="range" aria-label="回放位置" min="0" max={span} value={cursor} disabled={!span}
      aria-valuetext={reading} onPointerDown={() => setPlaying(false)} onChange={event => seek(event.target.valueAsNumber)} />
    <span id={reason}>{reading}</span>
  </footer>;
}

type Props = {
  run: AgentRun;
  context?: PanelContext;
  graph?: RunTrace;
  files?: RunFiles;
  initialRunID?: string;
  memberLabel?: string;
  onClose: () => void;
};

const standalone: PanelContext = { request, revision: 0, members: [] };

export default function TracePortal(props: Props) {
  return createPortal(<TraceDialog {...props} />, document.body);
}

export function TraceDialog({ run, context = standalone, graph: supplied, files, initialRunID = run.id, memberLabel, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const title = useId();
  const [query, setQuery] = useState("");
  const [opened, setOpened] = useState<string>();
  const [chosen, setChosen] = useState(initialRunID);
  const selector = useRef<HTMLSelectElement>(null);
  const relations = useRead<RunTrace>(context, context === standalone && !supplied && run.channel_id ?
    "/api/v1/me/agent-runs/" + id(run.id) + "/trace" : undefined, true);
  const response = supplied ?? relations.data;
  const graph = measuredRun(run, response) ? response : undefined;
  const overview = useMemo(() => graph && hasRelations(graph) ? collaborationTrace(graph) : undefined, [graph]);
  const entry = graph?.runs.find(item => item.id === chosen);
  const full = !!overview && !entry;
  const selectedID = full ? "" : entry?.id ?? run.id;
  const label = selectedID === run.id ? memberLabel || entry?.member_name : entry?.member_name;
  const linked = useRead<AgentRun>(context, entry && entry.id !== run.id ? "/api/v1/me/agent-runs/" + id(entry.id) : undefined, true);
  const current = selectedID === run.id ? run :
    graph && entry && linked.data && matchesRun(graph, entry, linked.data) ? linked.data : undefined;
  const shared = current === run ? files : undefined;
  const selectedFiles = useRunFiles(context, entry && !shared ? current : undefined);
  const trace = useMemo(() => {
    if (full) return overview;
    if (current && (!current.channel_id || entry)) return runTrace(current, entry);
  }, [full, overview, current, entry]);

  function inspect(id: string) {
    setQuery("");
    setOpened(undefined);
    setChosen(id);
    selector.current?.focus();
  }

  function clearSearch() {
    setQuery("");
    setOpened(undefined);
    search.current?.focus();
  }

  useEffect(() => {
    if (!dialog.current?.open) dialog.current?.showModal();
  }, []);

  return <dialog ref={dialog} className="ui-dialog trace-dialog" aria-labelledby={title}
    onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}
    onClose={event => {
      if (event.target === event.currentTarget) onClose();
    }} onKeyDown={event => {
      if (event.target instanceof Element && event.target.closest("dialog") !== event.currentTarget) return;
      if (event.key === "Escape") event.stopPropagation();
      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) {
        if (event.key === "Escape") event.preventDefault();
        return;
      }
      if (event.key === "Escape" && event.target === search.current && query) {
        event.preventDefault();
        clearSearch();
      }
      if (trace && (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "f") {
        event.preventDefault();
        search.current?.focus();
        search.current?.select();
      }
    }}>
    <div className="trace-layout">
      <header className="trace-header">
        <h2 id={title}>追踪</h2>
        {overview && <div className="trace-switch">
          {!full && <button type="button" className="button-ghost" onClick={() => inspect("")}><Icon name="back" size={14} />协作全程</button>}
          {current && <Avatar id={current.member_id} size={22} />}
          <select aria-label="切换追踪轮次" ref={selector} value={selectedID} onChange={event => inspect(event.target.value)}>
            {"HTMLSelectedContentElement" in window && <button type="button">{createElement("selectedcontent")}</button>}
            <option value="">协作全程 · 已认领 {overview.choices.length} 轮</option>
            {overview.choices.map((item, index) => {
              const name = graph?.runs[index].member_name;
              return <option value={item.id} key={item.id}>{name && name.length > 8 ? `第 ${index + 1} 轮 · ${name}` : item.label}</option>;
            })}
          </select>
        </div>}
        <div className="trace-find"><Icon name="search" size={15} />
          <input ref={search} type="search" aria-label="搜索步骤" aria-keyshortcuts="Control+f Meta+f"
            placeholder="搜索步骤" value={query} disabled={!trace}
            onChange={event => { setQuery(event.target.value); setOpened(undefined); }} />
          {query && <button type="button" className="icon-button" aria-label="清空步骤搜索"
            onClick={clearSearch}><Icon name="close" size={14} /></button>}
        </div>
        <button type="button" className="icon-button" aria-label="关闭追踪"
          onClick={() => dialog.current?.close()}><Icon name="close" size={16} /></button>
      </header>
      {trace ? <TraceBoard key={selectedID} context={context} trace={trace} files={shared ?? selectedFiles} query={query}
        opened={opened} setOpened={setOpened} inspect={inspect} run={current} memberLabel={label} /> :
        !graph && (relations.error || response) ? <p role="alert" className="trace-empty">本轮追踪不可用，无法核对来源或查看权限。</p> :
        linked.error || linked.data ? <p role="alert" className="trace-empty">无法查看该轮步骤，请返回协作全程。</p> :
          <p className="trace-empty" role="status">正在读取本轮步骤…</p>}
    </div>
  </dialog>;
}

type BoardProps = {
  context: PanelContext;
  files: RunFiles;
  trace: ReturnType<typeof runTrace> | ReturnType<typeof collaborationTrace>;
  run?: AgentRun;
  memberLabel?: string;
  query: string;
  opened?: string;
  setOpened: (id?: string) => void;
  inspect: (id: string) => void;
};

function TraceBoard({ context, trace, files, run, memberLabel, query, opened, setOpened, inspect }: BoardProps) {
  const [collapsed, setCollapsed] = useState(false);
  const { rows, longest, errors, span, from, clock } = trace;
  const overview = "choices" in trace;
  const measurement = overview ? undefined : trace.measurement;
  const filter = query.trim().toLowerCase();
  const matches = filter ? rows.filter(row =>
    [row.name, row.error, row.state, ...(row.targets?.map(target => target.label) ?? [])]
      .filter(Boolean)
      .join(" ")
      .toLowerCase()
      .includes(filter)) : rows;
  const percent = (value: number) => span ? 100 * (value - from) / span : 0;
  const timeline = useRef<HTMLOListElement>(null);
  const showParent = !overview && !!run && rows.length > 0 && (!filter || matches.length > 0);
  const parentExpanded = !collapsed || !!filter;
  const showSteps = !showParent || parentExpanded;
  const ownerName = memberLabel || run?.member_name || "成员不可见";

  function bar(row: Row) {
    if (row.at === undefined) return null;
    const left = percent(row.at);
    const width = span ? (row.interval ?? 0) / span * 100 : 0;
    const atEnd = !!row.failed && width < 2 && left >= 98;
    return <i key={row.id} data-end={atEnd || undefined} style={{ left: left + "%", width: width + "%" }}>
      {row.failed && <Icon name="close" size={10} />}
    </i>;
  }

  return <>
    <div className="trace-scroll">
      <TraceUsage trace={trace} run={run} />
      {run && measurement && <RunMessageLinks key={context.revision} run={run} context={context} measurement={measurement} />}
      {run && measurement && <RunFiles run={run} files={files} />}
      <div className="trace-axis">
        <span className="trace-axis-label">
          <Icon name="runs" size={14} />步骤
          {filter && rows.length ? <small>匹配 {matches.length} / {rows.length}</small> : null}
          {trace.observed && <span className="trace-scale-basis">按已记录的时间范围</span>}
        </span>
        {clock ? <div>{ticks.map(tick => <span key={tick}>{duration(clock * tick)}</span>)}</div> :
          <span className="trace-no-scale">未记录时间范围</span>}
        <span>时长</span>
      </div>
      <ol ref={timeline} className="trace-rows" aria-label="实际步骤">
        {showParent && run && <li className="trace-parent-item" role="presentation">
          <button type="button" className="trace-row trace-parent-row" aria-expanded={parentExpanded}
            onClick={() => { if (!filter) setCollapsed(value => !value); }}>
            <span className="trace-name">
              <Icon name="down" size={14} className="trace-chevron" />
              <Avatar id={run.member_id} size={20} />
              <span className="trace-caption" title={ownerName}>{ownerName}</span>
            </span>
            <span className="trace-track" aria-hidden="true">
              {span > 0 && <span className="trace-parent-rail" />}
              {rows.map(step => step.at !== undefined && <i key={step.id} data-kind={step.kind} data-failed={step.failed || undefined}
                style={{ left: percent(step.at) + "%", width: (span ? (step.interval ?? 0) / span * 100 : 0) + "%" }} />)}
            </span>
            <span className="trace-time">{trace.time}</span>
          </button>
        </li>}
        {showSteps && matches.map(step => {
          const singleTarget = step.targets?.length === 1 ? step.targets[0] : undefined;
          const multiTargets = (step.targets?.length ?? 0) > 1 ? step.targets : undefined;
          const hasErrorDetail = !!step.failed && !!step.error;
          const expandable = !!multiTargets || hasErrorDetail;
          const isOpen = expandable && opened === step.id;
          const badge = stepBadge(step);
          const caption = <>
            <span className="trace-caption" title={step.name}>{roundLabel(step.name, step.ordinal)}</span>
            {badge && <small className="trace-state" data-tone={traceStateTone(badge, step.failed)}>{badge}</small>}
          </>;
          const content = <>
            <span className="trace-name">
              {step.memberID ? <Avatar id={step.memberID} size={20} /> :
                <Icon name={stepIcons[step.icon]} size={16} />}
              {step.ordinal ? <span className="trace-round">{caption}</span> : caption}
            </span>
            <span className="trace-track" aria-hidden="true">
              {bar(step)}
            </span>
            <span className="trace-time">
              {rowTime(step)}
              {longest === step && <small className="trace-slowest">最慢</small>}
            </span>
          </>;
          return <li key={step.id} data-kind={step.kind} data-failed={step.failed || undefined} data-child={showParent || undefined}>
            {singleTarget ? <button type="button" className="trace-row" onClick={() => inspect(singleTarget.id)}>
              {content}
            </button> : expandable ? <button type="button" className="trace-row" aria-expanded={isOpen}
              onClick={() => setOpened(isOpen ? undefined : step.id)}>
              {content}
            </button> : <div className="trace-row">
              {content}
            </div>}
            {isOpen && hasErrorDetail && <pre className="trace-step-error" aria-label="错误详情">{step.error}</pre>}
            {isOpen && multiTargets && <div className="trace-targets" role="group" aria-label="查看本轮步骤">
              <span className="trace-targets-label">查看本轮步骤</span>
              <div className="trace-targets-list">
                {multiTargets.map(target => <button key={target.id} type="button" className="button-secondary" aria-label={target.label}
                  onClick={() => inspect(target.id)}>
                  <span>{roundLabel(target.label, target.ordinal)}</span><Icon name="expand" size={14} />
                </button>)}
              </div>
            </div>}
          </li>;
        })}
      </ol>
      {!matches.length && <p className="trace-empty">{rows.length ?
        <><span>没有匹配的步骤</span>，清空搜索可查看全部。</> : "本轮没有公开步骤"}</p>}
      <div className="trace-legend" role="group" aria-label={filter ? "原时间线图例" : "时间线图例"}>
        {filter && <small aria-hidden="true">原时间线图例</small>}
        <span hidden={!rows.some(row => row.kind === "model" || row.kind === "run")} className="trace-model">{overview ? "运行" : "调用模型"}</span>
        <span hidden={!rows.some(row => row.kind === "tool")} className="trace-tool">调用工具</span>
        <span hidden={!rows.some(row => row.kind === "handoff")} className="trace-handoff">交接</span>
        <span hidden={!rows.some(row => row.kind === "wait")} className="trace-wait">等待</span>
        <span hidden={!errors.length} className="trace-failed">失败</span>
      </div>
    </div>
    <Playback key={clock} span={trace.canReplay ? clock : 0} timeline={timeline} />
  </>;
}
