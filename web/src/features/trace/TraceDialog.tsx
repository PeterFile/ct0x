import { createElement, type RefObject, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Avatar } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import { request } from "../../api/client";
import type { AgentRun } from "../../api/types";
import { RunFiles, useRunFiles } from "../changes/RunFiles";
import { RunMessageLinks } from "../operations/RunMessageLinks";
import { id, type PanelContext, useRead } from "../operations/shared";
import { callCost, hasRelations, matchesRun, measuredRun, tokenCount, totalTokens, type RunTrace } from "./models";
import { collaborationTrace, duration, runTrace, type TraceStep } from "./trace";
import { TraceUsage } from "./TraceUsage";
import "./trace.css";

type Row = ReturnType<typeof runTrace>["rows"][number];

const toolIcons = { read: "file", write: "write", edit: "edit", command: "terminal", connector: "providers", tool: "settings" } as const;
const icons: Record<TraceStep["kind"], IconName> = { model: "providers", phase: "runs", wait: "journal", tool: "terminal", result: "stop", run: "members", handoff: "reconcile" };
const time = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", fractionalSecondDigits: 3, hour12: false });
const ticks = [0, 0.25, 0.5, 0.75, 1];

function actionGroups(rows: Row[]) {
  const groups: Row[][] = [];
  const intervals: Row[] = [];
  for (const row of rows) {
    if (row.auxiliary) {
      intervals.push(row);
      continue;
    }
    const last = groups.at(-1);
    if (row.group && last?.[0].group === row.group) last.push(row);
    else groups.push([row]);
  }
  return { groups, intervals };
}

function displayRows(groups: Row[][], opened: string | undefined) {
  return groups.flatMap(group => {
    const first = group[0];
    const parent = group.length > 1 ? "group-" + first.id : undefined;
    const steps = group.map(row => ({ id: row.id, bars: [row], expanded: opened === row.id, parent }));
    if (!parent) return steps;
    const expanded = opened === parent || steps.some(step => step.expanded);
    return [{ id: parent, bars: group, expanded, parent: undefined }, ...(expanded ? steps : [])];
  });
}

function stepTitle(rows: Row[]) {
  const details = [...new Set(rows.map(row => row.detail).filter(Boolean))];
  const preview = details.slice(0, 2).join("、") + (details.length > 2 ? "…" : "");
  const name = rows.length > 1 && rows[0].kind === "model" ? "模型调用" : rows[0].name;
  return name + (preview ? " · " + preview : "");
}

function rowTime(row: Row) {
  if (row.call) return totalTokens(row.call) + " Token";
  if (row.elapsed !== undefined) return duration(row.elapsed);
  if (row.point && row.end !== undefined) return "仅记录时刻";
  return "耗时未知";
}

function roundLabel(label: string, ordinal?: string) {
  return ordinal ? <><span>{label.slice(0, -ordinal.length)}</span><span className="trace-ordinal">{ordinal}</span></> : label;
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

function useStepHeading(id: string) {
  const [visibility, setVisibility] = useState<"hidden" | "wrapped" | "full">("hidden");
  useLayoutEffect(() => {
    const name = document.getElementById(id);
    const caption = name?.querySelector<HTMLElement>(".trace-caption");
    const root = name?.closest(".trace-scroll");
    const axis = root?.querySelector(".trace-axis");
    if (!name || !caption || !root || !axis || typeof IntersectionObserver === "undefined") return;
    const measure = () => {
      const box = name.getBoundingClientRect();
      const viewport = root.getBoundingClientRect();
      const visible = box.width > 0 && box.top >= axis.getBoundingClientRect().bottom && box.bottom <= viewport.bottom;
      const line = parseFloat(getComputedStyle(caption).lineHeight);
      const full = caption.clientWidth && caption.scrollWidth <= caption.clientWidth && caption.scrollHeight <= line + 1;
      setVisibility(!visible ? "hidden" : full ? "full" : "wrapped");
    };
    let observer: IntersectionObserver;
    const observe = () => {
      observer?.disconnect();
      observer = new IntersectionObserver(measure, { root, rootMargin: `-${axis.clientHeight}px 0px 0px`, threshold: 0.999 });
      observer.observe(name);
      measure();
    };
    observe();
    const resize = typeof ResizeObserver !== "undefined" && new ResizeObserver(observe);
    if (resize) {
      resize.observe(axis);
      resize.observe(caption);
    }
    return () => {
      observer.disconnect();
      if (resize) resize.disconnect();
    };
  }, [id]);
  return visibility;
}

function StepDetail({ row, inspect, heading }: { row: Row; inspect: (id: string) => void; heading: string }) {
  const title = useStepHeading(heading);
  const statusShown = title !== "hidden" && (stepBadge(row) === row.state || row.kind === "result");
  const detailShown = title === "full" && !row.detail?.endsWith("…") && !row.detail?.endsWith("...");
  return <dl className="trace-detail" aria-label="步骤详情" aria-describedby={heading}>
    <div><dt>来源</dt><dd>{row.source}</dd></div>
    {!statusShown && <div><dt>状态</dt><dd><span className="trace-state" data-tone={traceStateTone(row.state, row.failed)}>{row.state}</span></dd></div>}
    {row.start !== undefined && <div><dt>{row.queued ? "进入等待" : "开始时间"}</dt><dd>{time.format(row.start)}</dd></div>}
    {row.end !== undefined && <div><dt>{row.point ? "记录时间" : row.queued && row.state === "已开始执行" ? "开始执行" : "结束时间"}</dt>
      <dd>{time.format(row.end)}</dd></div>}
    {row.detail && !row.targets && !detailShown && <div><dt>{row.call ? "模型" : "内容"}</dt><dd>{row.detail}</dd></div>}
    {row.call && <>
      <div><dt>输入</dt><dd>{tokenCount(row.call.input)}</dd></div>
      <div><dt>输出</dt><dd>{tokenCount(row.call.output)}</dd></div>
      <div><dt>缓存读取</dt><dd>{tokenCount(row.call.cache_read)}</dd></div>
      <div><dt>缓存写入</dt><dd>{row.call.cache_write_unknown ? "未知" : tokenCount(row.call.cache_write)}
        {row.call.cache_write_unknown && tokenCount(row.call.input) !== "未知" && <span className="trace-note">（已计入输入）</span>}
      </dd></div>
      <div><dt>费用</dt><dd>{callCost(row.call)}</dd></div>
    </>}
    {row.targets && <div className="trace-targets"><dt>查看本轮步骤</dt>
      <dd>{row.targets.map(target => <button key={target.id} type="button" className="button-secondary" aria-label={target.label}
        onClick={() => inspect(target.id)}>
        <span>{roundLabel(target.label, target.ordinal)}</span><Icon name="expand" size={14} />
      </button>)}</dd></div>}
  </dl>;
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
    <button type="button" className="button-ghost" disabled={!span} aria-label="回到起点" data-tip="回到起点" onClick={() => seek(0)}>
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
  const label = selectedID === run.id ? memberLabel || entry?.member_name : undefined;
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
          {query && <button type="button" className="icon-button" aria-label="清空步骤搜索" data-tip="清空步骤搜索"
            onClick={clearSearch}><Icon name="close" size={14} /></button>}
        </div>
        <button type="button" className="icon-button" aria-label="关闭追踪" data-tip="关闭追踪 · Esc"
          onClick={() => dialog.current?.close()}><Icon name="close" size={16} /></button>
      </header>
      {trace ? <TraceBoard key={selectedID} context={context} trace={trace} files={shared ?? selectedFiles} query={query} opened={opened} setOpened={setOpened}
        clearSearch={() => setQuery("")} inspect={inspect} run={current} inSelector={!!overview}
        memberLabel={overview && label === entry?.member_name ? undefined : label} /> :
        !graph && (relations.error || response) ? <p role="alert" className="trace-empty">本轮追踪不可用，无法核对来源或查看权限。</p> :
        linked.error || linked.data ? <p role="alert" className="trace-empty">无法查看该轮步骤，请返回协作全程。</p> :
          <p className="trace-empty" role="status">正在读取本轮步骤…</p>}
    </div>
  </dialog>;
}

type BoardProps = {
  context: PanelContext;
  inSelector: boolean;
  files: RunFiles;
  trace: ReturnType<typeof runTrace> | ReturnType<typeof collaborationTrace>;
  run?: AgentRun;
  memberLabel?: string;
  query: string;
  opened?: string;
  setOpened: (id?: string) => void;
  clearSearch: () => void;
  inspect: (id: string) => void;
};

function TraceBoard({ context, trace, files, run, memberLabel, inSelector, query, opened, setOpened, clearSearch, inspect }: BoardProps) {
  const selected = useRef<HTMLButtonElement>(null);
  const heading = useId();
  const [showAll, setShowAll] = useState(false);
  const { rows, longest, errors, span, from } = trace;
  const { clock } = trace;
  const overview = "choices" in trace;
  const measurement = overview ? undefined : trace.measurement;
  const lead = overview || query.trim() ? undefined : trace.leadIn;
  const prep = lead?.preparation;
  const preparation = !lead || prep === undefined ? undefined : prep === lead.elapsed ? "全部用于准备" :
    "准备 " + (duration(prep) === duration(lead.elapsed) ? prep.toLocaleString("zh-CN") + " 毫秒" : duration(prep));
  const filter = query.trim().toLowerCase();
  const actions = useMemo(() => actionGroups(rows), [rows]);
  const canToggle = !filter && actions.groups.length < rows.length;
  const condensed = canToggle && !showAll;
  const intervals = condensed ? actions.intervals : [];
  const matches = filter ? rows.filter(row =>
    [row.name, row.detail, row.source, row.state].join(" ").toLowerCase().includes(filter)) : rows;
  const groups = filter || showAll ? matches.map(row => [row]) : actions.groups;
  const visible = displayRows(groups, opened);
  const percent = (value: number) => span ? 100 * (value - from) / span : 0;
  const errorIndex = errors.findIndex(row => row.id === opened);
  const timeline = useRef<HTMLOListElement>(null);

  useLayoutEffect(() => {
    if (opened) {
      selected.current?.focus({ preventScroll: true });
      selected.current?.scrollIntoView?.({ block: "center" });
    }
  }, [opened, filter, showAll]);

  function locate(row?: Row) {
    clearSearch();
    if (row?.auxiliary) setShowAll(true);
    setOpened(row?.id);
    if (row?.id === opened) selected.current?.focus();
  }

  function bar(row: Row) {
    return row.at !== undefined && <i key={row.id} data-kind={row.auxiliary ? row.kind : undefined}
      style={{ left: percent(row.at) + "%", width: (span ? (row.interval ?? 0) / span * 100 : 0) + "%" }} />;
  }

  return <>
    <div className="trace-scroll">
      <TraceUsage trace={trace} run={run} />
      {run && measurement && <RunMessageLinks key={context.revision} run={run} context={context} measurement={measurement} />}
      {run && measurement && <RunFiles run={run} files={files} />}
      <div className="trace-toolbar">
        {run && (!inSelector || memberLabel) && <strong>
          {!inSelector && <Avatar id={run.member_id} size={24} />}{memberLabel || run.member_name || "成员不可见"}
        </strong>}
        <div className="trace-quantity" role="status">
          {filter && rows.length ? <>匹配 {matches.length} / {rows.length} · 仅筛选步骤</> :
            condensed ? `主要步骤 · ${groups.length} 组` : `实际步骤 · ${rows.length}`}
        </div>
        {!!rows.length && <div className="trace-actions">
          {canToggle && <button type="button" className="button-ghost" onClick={() => {
            setOpened(undefined);
            setShowAll(!showAll);
          }}>{showAll ? "主要步骤" : "全部记录"}</button>}
          <button type="button" className="button-secondary" disabled={!longest} onClick={() => locate(longest)}>最慢步骤</button>
          {!!errors.length && <button type="button" className="button-secondary" onClick={() => locate(errors[(errorIndex + 1) % errors.length])}>
            {errors.length > 1 ? "下一处错误" : "定位错误"}
          </button>}
        </div>}
      </div>
      <div className="trace-axis">
        <span>
          {trace.observed && <span className="trace-scale-basis">按已记录的时间范围</span>}
        </span>
        {clock ? <div>{ticks.map(tick => <span key={tick}>{duration(clock * tick)}</span>)}</div> :
          <span className="trace-no-scale">未记录时间范围</span>}
        <span>{overview ? "时长" : condensed ? "时长、用量或次数" : measurement?.usage_calls?.length ? "时长或用量" : "时长"}</span>
      </div>
      <ol ref={timeline} className="trace-rows" aria-label="实际步骤">
        {!!intervals.length && <li role="presentation">
          <button type="button" className="trace-row" data-tip="查看阶段和排队明细"
            onClick={() => locate(longest?.auxiliary ? longest : intervals[0])}>
            <span className="trace-name"><Icon name="runs" size={16} />阶段概览<Icon name="expand" size={14} />
              <span className="sr-only">查看阶段和排队明细，共 {intervals.length} 段</span>
            </span>
            <span className="trace-track" aria-hidden="true">{intervals.map(bar)}</span>
            <span className="trace-time">{longest?.auxiliary ? <>{rowTime(longest)}<small>最慢</small></> :
              intervals.length === 1 ? rowTime(intervals[0]) : intervals.length + " 段"}</span>
          </button>
        </li>}
        {lead && <li role="presentation" className="trace-lead">
          <button type="button" className="trace-row trace-intro" aria-expanded={opened === "lead"}
            onClick={() => setOpened(opened === "lead" ? undefined : "lead")}>
            <span className="trace-name"><Icon name="journal" size={16} /><span>首条记录前</span>
              {preparation && <small>{preparation}</small>}
            </span>
            <span className="trace-track" aria-hidden="true">
              <i style={{ left: 0, width: lead.elapsed / span * 100 + "%" }}>
                {lead.preparation !== undefined && <b style={{ width: lead.preparation / lead.elapsed * 100 + "%" }} />}
              </i>
            </span>
            <span className="trace-time">{duration(lead.elapsed)}</span>
          </button>
          {opened === "lead" && <dl className="trace-detail" aria-label="首条记录前的耗时">
            <div><dt>运行开始</dt><dd>{time.format(from)}</dd></div>
            {lead.preparation !== undefined && <>
              <div><dt>运行开始至执行端接收</dt><dd>{duration(lead.preparation)}</dd></div>
              <div><dt>接收至首条记录</dt><dd>{duration(lead.elapsed - lead.preparation)}</dd></div>
            </>}
            <div><dt>首条可见记录</dt><dd>{time.format(from + lead.elapsed)}</dd></div>
          </dl>}
        </li>}
        {visible.map(row => {
          const { id, bars, expanded, parent } = row;
          const step = bars[0];
          const summary = bars.length > 1;
          const label = stepTitle(bars);
          const badge = stepBadge(step);
          const caption = <>
            <span className="trace-caption" title={label}>{roundLabel(label, step.ordinal)}</span>
            {badge && <small className="trace-state" data-tone={traceStateTone(badge, step.failed)}>{badge}</small>}
          </>;
          return <li key={id} data-kind={step.kind} data-failed={step.failed} data-child={!!parent} data-group={summary}>
            <button type="button" className="trace-row" ref={opened === id ? selected : undefined}
              aria-expanded={expanded} onClick={() => setOpened(expanded ? parent : id)}>
              <span className="trace-name" id={expanded && !summary ? heading : undefined}>
                {summary && <Icon name="down" size={14} />}
                {step.memberID ? <Avatar id={step.memberID} size={20} /> :
                  <Icon name={step.toolKind ? toolIcons[step.toolKind] : icons[step.kind]} size={16} />}
                {step.ordinal ? <span className="trace-round">{caption}</span> : caption}
              </span>
              <span className="trace-track" aria-hidden="true">
                {bars.map(bar)}
              </span>
              <span className="trace-time">{summary ? bars.length + " 次" : rowTime(step)}
                {longest && bars.includes(longest) && !(summary && expanded) && <small>最慢</small>}
              </span>
            </button>
            {!summary && expanded && <StepDetail row={step} inspect={inspect} heading={heading} />}
          </li>;
        })}
      </ol>
      {!visible.length && <p className="trace-empty">{rows.length ?
        <><span>没有匹配的步骤</span>，清空搜索可查看全部。</> : "本轮没有公开步骤"}</p>}
      <div className="trace-legend" role="group" aria-label={filter ? "原时间线图例" : "时间线图例"}>
        {filter && <small aria-hidden="true">原时间线图例</small>}
        <span hidden={!rows.some(row => row.kind === "phase" || row.kind === "run")}>{overview ? "运行" : "公开阶段"}</span>
        <span hidden={!rows.some(row => row.kind === "tool")}>工具</span>
        <span hidden={!rows.some(row => row.kind === "handoff")} className="trace-handoff">交接</span>
        <span hidden={!rows.some(row => row.kind === "wait")} className="trace-wait">等待</span>
        <span hidden={!rows.some(row => row.kind === "model")} className="trace-point-key">模型记录点</span>
        <span hidden={!errors.length}>失败</span>
      </div>
    </div>
    <Playback key={clock} span={trace.canReplay ? clock : 0} timeline={timeline} />
  </>;
}
