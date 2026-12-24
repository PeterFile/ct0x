import { createElement, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type RefObject, type WheelEvent } from "react";
import { createPortal } from "react-dom";
import { Avatar } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import { request } from "../../api/client";
import type { AgentRun } from "../../api/types";
import { RunFiles, useRunFiles } from "../changes/RunFiles";
import { RunMessageLinks } from "../operations/RunMessageLinks";
import { id, type PanelContext, useRead } from "../operations/shared";
import { hasRelations, matchesRun, measuredRun, type RunTrace } from "./models";
import { collaborationTrace, duration, projectReplayMetrics, runTrace, type TraceStepIcon } from "./trace";
import { openDialogStep } from "../../ui/dialogStep";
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
const replaySpeeds = [1, 2, 5, 10];

const matrixCells: { x: number; y: number; group: string }[] = [];
for (let r = 0; r < 5; r++) {
  for (let c = 0; c < 5; c++) {
    let group = "trace-mx-dim";
    if (r === 2 && c === 2) group = "trace-mx-core";
    else if ((r === 0 || r === 4) && (c === 0 || c === 4)) group = "trace-mx-corner";
    else if ((r === 1 || r === 3) && (c === 1 || c === 3)) group = "trace-mx-diag";
    else if ((r === 2 && (c === 1 || c === 3)) || (c === 2 && (r === 1 || r === 3))) group = "trace-mx-inner";
    else if ((r === 2 && (c === 0 || c === 4)) || (c === 2 && (r === 0 || r === 4))) group = "trace-mx-outer";
    matrixCells.push({ x: 1 + c * 3, y: 1 + r * 3, group });
  }
}

function TraceMatrix({ className }: { className?: string }) {
  const gradId = useId();
  return <svg className={className ? `trace-matrix ${className}` : "trace-matrix"} width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
    <defs>
      <linearGradient id={gradId} x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" className="trace-mx-stop-1" />
        <stop offset="50%" className="trace-mx-stop-2" />
        <stop offset="100%" className="trace-mx-stop-3" />
      </linearGradient>
    </defs>
    {matrixCells.map((cell, index) => <rect key={index} x={cell.x} y={cell.y} width="2" height="2" rx="0.6"
      className={cell.group} fill={cell.group === "trace-mx-dim" ? undefined : `url(#${gradId})`} />)}
  </svg>;
}

type ProjectedRow = {
  row: Row;
  running: boolean;
  failed: boolean;
  left?: number;
  width?: number;
  elapsed?: number;
};

function rowTime(row: Row) {
  if (row.elapsed !== undefined) return duration(row.elapsed);
  if (row.point && row.end !== undefined) return "仅记录时刻";
  return "耗时未知";
}

function roundLabel(label: string, ordinal?: string) {
  return ordinal && label.endsWith(ordinal) ?
    <><span>{label.slice(0, -ordinal.length)}</span><span className="trace-ordinal">{ordinal}</span></> : label;
}

function stepBadge(step: Row, running = false) {
  if (running) return "进行中";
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

function matchesFilter(row: Row, filter: string) {
  return [row.name, row.error, row.state, ...(row.targets?.map(target => target.label) ?? [])]
    .filter(Boolean)
    .join(" ")
    .toLowerCase()
    .includes(filter);
}

type Props = {
  run: AgentRun;
  context?: PanelContext;
  graph?: RunTrace;
  files?: RunFiles;
  trigger?: RefObject<HTMLElement | null>;
  initialRunID?: string;
  memberLabel?: string;
  onClose: () => void;
};

const standalone: PanelContext = { request, revision: 0, members: [] };

export default function TracePortal(props: Props) {
  return createPortal(<TraceDialog {...props} />, document.body);
}

export function TraceDialog({ trigger, run, context = standalone, graph: supplied, files, initialRunID = run.id, memberLabel, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const title = useId();
  const [query, setQuery] = useState("");
  const [opened, setOpened] = useState<string>();
  const [chosen, setChosen] = useState(initialRunID);
  const [replaying, setReplaying] = useState(false);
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

  const statusPill = useMemo(() => {
    if (!trace) return undefined;
    if (replaying) return { tone: "running" as const, label: "回放中", animated: true };
    const states = full ? (graph?.runs.map(item => item.state) ?? []) : current ? [current.state] : [];
    if (states.some(state => state === "running" || state === "starting" || state === "cancel_requested")) {
      return { tone: "running" as const, label: "进行中", animated: true };
    }
    if (states.some(state => state === "failed" || state === "failed_reconciled")) {
      return { tone: "failed" as const, label: "已失败", animated: false };
    }
    if (states.some(state => state === "aborted" || state === "aborted_after_crash")) {
      return { tone: "neutral" as const, label: "已终止", animated: false };
    }
    if (states.some(state => state === "truncated")) return { tone: "neutral" as const, label: "输出截断", animated: false };
    if (states.some(state => state === "unknown")) return { tone: "neutral" as const, label: "结果未知", animated: false };
    if (states.some(state => state === "not_started")) return { tone: "neutral" as const, label: "未启动", animated: false };
    return { tone: "done" as const, label: "已完成", animated: false };
  }, [trace, replaying, current, full, graph?.runs]);

  function inspect(id: string) {
    setQuery("");
    setOpened(undefined);
    setReplaying(false);
    setChosen(id);
    selector.current?.focus();
  }

  function clearSearch() {
    setQuery("");
    setOpened(undefined);
    search.current?.focus();
  }

  useEffect(() => openDialogStep(dialog.current!, trigger?.current), [trigger]);

  return <dialog ref={dialog} className="ui-dialog trace-dialog" aria-labelledby={title}
    onClick={event => { if (event.target === event.currentTarget) dialog.current?.close(); }}
    onClose={event => {
      if (event.target === event.currentTarget && !event.currentTarget.dataset.suspended && !event.currentTarget.open) onClose();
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
        <span className="trace-title-group">
          <span className="trace-title-icon" aria-hidden="true"><Icon name="runs" size={15} /></span>
          <h2 id={title}>追踪</h2>
          {statusPill && <span className="trace-status-pill" data-tone={statusPill.tone}>
            {statusPill.animated ? <TraceMatrix /> : <i className="trace-status-dot" aria-hidden="true" />}
            {statusPill.label}
          </span>}
        </span>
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
        opened={opened} setOpened={setOpened} inspect={inspect} run={current} memberLabel={label} onReplayState={setReplaying} /> :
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
  onReplayState: (replaying: boolean) => void;
};

function TraceBoard({ context, trace, files, run, memberLabel, query, opened, setOpened, inspect, onReplayState }: BoardProps) {
  const [collapsed, setCollapsed] = useState(false);
  const [replay, setReplay] = useState<number | null>(null);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(1);
  const reason = useId();
  const { rows, longest, errors, span, from, clock } = trace;
  const overview = "choices" in trace;
  const measurement = overview ? undefined : trace.measurement;
  const replaySpan = trace.canReplay ? clock : 0;
  const activeReplay = replay !== null && replaySpan > 0 ? Math.min(Math.max(0, replay), replaySpan) : null;
  const replaying = activeReplay !== null;
  const replayRef = useRef<number | null>(activeReplay);
  const replayTickRef = useRef<number>(0);
  replayRef.current = activeReplay;
  const scrollArea = useRef<HTMLDivElement>(null);
  const axisRow = useRef<HTMLDivElement>(null);
  const timeline = useRef<HTMLOListElement>(null);
  const axisTrack = useRef<HTMLDivElement>(null);
  const followLatest = useRef(true);
  const lastProgramScroll = useRef(0);
  const lastScrollTop = useRef(0);
  const prevReplaying = useRef(false);

  useEffect(() => {
    onReplayState(replaying);
    return () => onReplayState(false);
  }, [onReplayState, replaying]);

  useEffect(() => {
    if (!playing || replaySpan <= 0) return;
    let frame = 0;
    replayTickRef.current = performance.now();
    const tick = () => {
      const now = performance.now();
      const dt = Math.max(0, now - replayTickRef.current);
      replayTickRef.current = now;
      const next = (replayRef.current ?? 0) + dt * speed;
      if (next >= replaySpan) {
        replayRef.current = null;
        setPlaying(false);
        setReplay(null);
        return;
      }
      replayRef.current = next;
      setReplay(next);
      frame = window.requestAnimationFrame(tick);
    };
    frame = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(frame);
  }, [playing, speed, replaySpan]);

  useLayoutEffect(() => {
    const pct = replaying && replaySpan > 0
      ? Math.min(100, Math.max(0, activeReplay / replaySpan * 100)) + "%"
      : "";
    for (const node of [timeline.current, axisTrack.current]) {
      if (!node) continue;
      if (pct) {
        node.style.setProperty("--playhead", pct);
        node.setAttribute("data-replaying", "true");
      } else {
        node.style.removeProperty("--playhead");
        node.removeAttribute("data-replaying");
      }
    }
  }, [activeReplay, replaying, replaySpan]);

  const filter = query.trim().toLowerCase();
  const fullMatches = filter ? rows.filter(row => matchesFilter(row, filter)) : rows;
  const percent = (value: number) => span ? 100 * (value - from) / span : 0;

  useLayoutEffect(() => {
    const axis = axisRow.current;
    const scroller = scrollArea.current;
    if (!axis || !scroller) return;
    const sync = () => {
      const height = axis.offsetHeight || Math.round(axis.getBoundingClientRect().height);
      if (height > 0) scroller.style.setProperty("--trace-axis-height", `${height}px`);
    };
    sync();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(sync);
    observer.observe(axis);
    return () => observer.disconnect();
  }, [filter, clock, trace.observed]);

  const projected: ProjectedRow[] = useMemo(() => {
    if (!replaying) {
      return rows.map(row => ({
        row,
        running: false,
        failed: !!row.failed,
        left: row.at !== undefined ? percent(row.at) : undefined,
        width: row.at !== undefined ? (span ? (row.interval ?? 0) / span * 100 : 0) : undefined,
        elapsed: row.elapsed,
      }));
    }
    const replayNow = from + activeReplay;
    const items: ProjectedRow[] = [];
    for (const row of rows) {
      const startAt = row.start ?? row.at;
      if (startAt === undefined) continue;
      if (!(startAt < replayNow || (replayNow > from && startAt <= replayNow))) continue;
      const endAt = row.end ?? row.at;
      const running = endAt === undefined || endAt > replayNow;
      const failed = !running && !!row.failed;
      const left = percent(startAt);
      const rawWidth = span ? (running ? Math.max(0, replayNow - startAt) : (row.interval ?? 0)) / span * 100 : 0;
      const width = Math.min(Math.max(0, rawWidth), Math.max(0, 100 - left));
      const elapsed = running ? Math.max(0, replayNow - startAt) : row.elapsed;
      items.push({ row, running, failed, left, width, elapsed });
    }
    return items;
  }, [activeReplay, from, replaying, rows, span]);

  const visibleRows = filter ? projected.filter(item => matchesFilter(item.row, filter)) : projected;
  const activeLongest = useMemo(() => {
    if (!replaying) return longest;
    const finished = projected.filter(item => !item.running && (item.row.elapsed ?? 0) > 0);
    if (finished.length < 2) return undefined;
    return finished.reduce((best, item) => (item.row.elapsed ?? 0) > (best.row.elapsed ?? 0) ? item : best).row;
  }, [longest, projected, replaying]);

  const replayMetrics = useMemo(() => {
    if (!replaying) return undefined;
    return projectReplayMetrics(trace, activeReplay, replaySpan, projected, overview);
  }, [activeReplay, overview, projected, replaySpan, replaying, trace]);

  const showParent = !overview && !!run && rows.length > 0 && (!filter || fullMatches.length > 0);
  const parentExpanded = !collapsed || !!filter;
  const showSteps = !showParent || parentExpanded;
  const ownerName = memberLabel || run?.member_name || "成员不可见";
  const cursor = Math.round(activeReplay ?? replaySpan);
  const reading = replaySpan ? duration(cursor) : "时间不足";
  const latestKey = visibleRows.length ? `${visibleRows.length}:${visibleRows[visibleRows.length - 1].row.id}` : "0";
  const atReplayStart = replaying && activeReplay === 0;

  useLayoutEffect(() => {
    const scroller = scrollArea.current;
    const endedReplay = prevReplaying.current && !replaying;
    prevReplaying.current = replaying;
    if (!scroller || !showSteps || !followLatest.current) return;
    if (atReplayStart) {
      scroller.scrollTop = 0;
      lastProgramScroll.current = 0;
      lastScrollTop.current = 0;
      return;
    }
    if (replaying || endedReplay) {
      const target = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
      scroller.scrollTop = target;
      lastProgramScroll.current = target;
      lastScrollTop.current = target;
    }
  }, [replaying, latestKey, showSteps, atReplayStart]);

  function handleScrollWheel(event: WheelEvent<HTMLDivElement>) {
    if (replaying && event.deltaY < 0) followLatest.current = false;
  }

  function handleScroll() {
    const scroller = scrollArea.current;
    if (!scroller || !replaying) return;
    const currentTop = scroller.scrollTop;
    const movingDown = currentTop > lastScrollTop.current;
    const movingUp = currentTop < lastScrollTop.current;
    lastScrollTop.current = currentTop;
    const remaining = scroller.scrollHeight - currentTop - scroller.clientHeight;
    if (movingUp || currentTop < lastProgramScroll.current - 2) {
      followLatest.current = false;
    } else if (movingDown && remaining <= 24) {
      followLatest.current = true;
    }
  }

  function togglePlay() {
    if (playing) {
      setPlaying(false);
      return;
    }
    followLatest.current = true;
    replayTickRef.current = performance.now();
    if (!replaying) {
      replayRef.current = 0;
      setReplay(0);
    }
    setPlaying(true);
  }

  function restartReplay() {
    followLatest.current = true;
    replayRef.current = 0;
    replayTickRef.current = performance.now();
    setReplay(0);
    setPlaying(true);
  }

  function stopReplay() {
    followLatest.current = false;
    replayRef.current = null;
    setPlaying(false);
    setReplay(null);
  }

  function seekReplay(ms: number) {
    setPlaying(false);
    followLatest.current = true;
    if (ms >= replaySpan) {
      replayRef.current = null;
      setReplay(null);
      return;
    }
    const next = Math.max(0, ms);
    replayRef.current = next;
    setReplay(next);
  }

  function bar(item: ProjectedRow) {
    if (item.left === undefined) return null;
    const width = item.width ?? 0;
    const atEnd = item.failed && width < 2 && item.left >= 98;
    return <i key={item.row.id} data-end={atEnd || undefined} data-running={item.running || undefined}
      style={{ left: item.left + "%", width: width + "%" }}>
      {item.failed && <Icon name="close" size={10} />}
    </i>;
  }

  return <>
    <div className="trace-pinned-top">
      <TraceUsage trace={trace} run={run} replay={replayMetrics} />
      {run && measurement && <RunMessageLinks key={context.revision} run={run} context={context} measurement={measurement} />}
      {run && measurement && <RunFiles run={run} files={files} />}
    </div>
    <div ref={scrollArea} className="trace-scroll" onWheel={handleScrollWheel} onScroll={handleScroll}>
      <div ref={axisRow} className="trace-axis">
        <span className="trace-axis-label">
          <Icon name="runs" size={14} />步骤
          {filter && rows.length ? <small>匹配 {fullMatches.length} / {rows.length}</small> : null}
          {trace.observed && <span className="trace-scale-basis">按已记录的时间范围</span>}
        </span>
        {clock ? <div ref={axisTrack} className="trace-axis-ticks">{ticks.map(tick => <span key={tick}>{duration(clock * tick)}</span>)}</div> :
          <span className="trace-no-scale">未记录时间范围</span>}
        <span>时长</span>
      </div>
      <ol ref={timeline} className="trace-rows" aria-label="实际步骤">
        {showParent && run && <li className="trace-parent-item" role="presentation" data-running={replaying || undefined}>
          <button type="button" className="trace-row trace-parent-row" aria-expanded={parentExpanded}
            onClick={() => { if (!filter) setCollapsed(value => !value); }}>
            <span className="trace-name">
              <Icon name="down" size={14} className="trace-chevron" />
              <span className="trace-avatar-well"><Avatar id={run.member_id} size={20} /></span>
              <span className="trace-caption" title={ownerName}>{ownerName}</span>
            </span>
            <span className="trace-track" aria-hidden="true">
              {span > 0 && <span className="trace-parent-rail" data-running={replaying || undefined} />}
              {projected.map(item => item.left !== undefined && <i key={item.row.id} data-kind={item.row.kind}
                data-failed={item.failed || undefined} data-running={item.running || undefined}
                style={{ left: item.left + "%", width: (item.width ?? 0) + "%" }} />)}
            </span>
            <span className="trace-time" data-running={replaying || undefined}>{replaying ? duration(Math.round(activeReplay)) : trace.time}</span>
          </button>
        </li>}
        {showSteps && visibleRows.map(item => {
          const step = item.row;
          const singleTarget = step.targets?.length === 1 ? step.targets[0] : undefined;
          const multiTargets = (step.targets?.length ?? 0) > 1 ? step.targets : undefined;
          const hasErrorDetail = item.failed && !!step.error;
          const expandable = !!multiTargets || hasErrorDetail;
          const isOpen = expandable && opened === step.id;
          const badge = stepBadge(step, item.running);
          const caption = <>
            <span className="trace-caption" title={step.name}>{roundLabel(step.name, step.ordinal)}</span>
            {badge && <small className="trace-state" data-tone={traceStateTone(badge, item.failed)}>{badge}</small>}
          </>;
          const content = <>
            <span className="trace-name">
              {step.memberID ? <span className="trace-avatar-well"><Avatar id={step.memberID} size={20} /></span> :
                <Icon name={stepIcons[step.icon]} size={16} />}
              {step.ordinal ? <span className="trace-round">{caption}</span> : caption}
            </span>
            <span className="trace-track" aria-hidden="true">
              {bar(item)}
            </span>
            <span className="trace-time" data-running={item.running || undefined}>
              {item.running ? duration(Math.round(item.elapsed ?? 0)) : rowTime(step)}
              {activeLongest === step && <small className="trace-slowest">最慢</small>}
            </span>
          </>;
          return <li key={step.id} data-kind={step.kind} data-failed={item.failed || undefined}
            data-running={item.running || undefined} data-child={showParent || undefined}>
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
      {!rows.length ? <p className="trace-empty">本轮没有公开步骤</p> :
        filter && !fullMatches.length ? <p className="trace-empty"><span>没有匹配的步骤</span>，清空搜索可查看全部。</p> : null}
    </div>
    <footer className="trace-playback">
      <div className="trace-replay-controls" role="group" aria-label="时间轴回放" aria-describedby={replaySpan ? undefined : reason}>
        <button type="button" className="button-secondary trace-replay-play" disabled={!replaySpan} onClick={togglePlay}>
          <Icon name={playing ? "pause" : "resume"} size={14} />
          {playing ? "暂停" : replaying ? "继续" : "回放"}
        </button>
        <button type="button" className="button-ghost" disabled={!replaySpan} aria-label="从头重放" onClick={restartReplay}>
          <Icon name="restart" size={14} />
        </button>
        {replaying && <button type="button" className="button-ghost" aria-label="结束重放" onClick={stopReplay}>
          <Icon name="stop" size={13} />
        </button>}
        <select aria-label="回放速度" value={speed} disabled={!replaySpan} onChange={event => setSpeed(Number(event.target.value))}>
          {replaySpeeds.map(option => <option key={option} value={option}>{option}×</option>)}
        </select>
        <input type="range" aria-label="回放位置" min={0} max={replaySpan} value={cursor} disabled={!replaySpan}
          aria-valuetext={reading} onPointerDown={() => setPlaying(false)}
          onChange={event => seekReplay(event.target.valueAsNumber)} />
        <span className="trace-replay-time" id={reason}>{reading}</span>
      </div>
      <div className="trace-legend" role="group" aria-label={filter ? "原时间线图例" : "时间线图例"}>
        {filter && <small aria-hidden="true">原时间线图例</small>}
        <span hidden={!rows.some(row => row.kind === "model" || row.kind === "run")} className="trace-model">{overview ? "运行" : "调用模型"}</span>
        <span hidden={!rows.some(row => row.kind === "tool")} className="trace-tool">调用工具</span>
        <span hidden={!rows.some(row => row.kind === "handoff")} className="trace-handoff">交接</span>
        <span hidden={!rows.some(row => row.kind === "wait")} className="trace-wait">等待</span>
        <span hidden={!errors.length} className="trace-failed">失败</span>
        {replaying && <span className="trace-running-legend"><TraceMatrix />进行中</span>}
      </div>
    </footer>
  </>;
}
