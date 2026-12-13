import { type RefObject, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import type { AgentRun } from "../../api/types";
import { RunMessageLinks } from "../operations/RunMessageLinks";
import type { PanelContext } from "../operations/shared";
import { callCost, publicModel, tokenCount, totalTokens, type MeasuredRun } from "./models";
import { duration, runTrace, type TraceStep } from "./trace";
import "./trace.css";

type Row = ReturnType<typeof runTrace>["rows"][number];

const icons: Record<TraceStep["kind"], IconName> = { model: "providers", phase: "runs", wait: "journal", tool: "terminal", file: "file", result: "stop" };
const time = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", fractionalSecondDigits: 3, hour12: false });
const ticks = [0, 0.25, 0.5, 0.75, 1];

function rowTime(row: Row) {
  if (row.call) return totalTokens(row.call) + " Token";
  if (row.elapsed !== undefined) return duration(row.elapsed);
  if (row.point && row.end !== undefined) return "仅记录时刻";
  return "耗时未知";
}

function StepDetail({ row }: { row: Row }) {
  return <dl className="trace-detail" aria-label="步骤详情">
    <div><dt>来源</dt><dd>{row.source}</dd></div>
    <div><dt>状态</dt><dd>{row.state}</dd></div>
    {row.start !== undefined && <div><dt>开始时间</dt><dd>{time.format(row.start)}</dd></div>}
    {row.end !== undefined && <div><dt>{row.point ? "记录时间" : "结束时间"}</dt><dd>{time.format(row.end)}</dd></div>}
    {row.detail && <div><dt>{row.call ? "模型" : "内容"}</dt><dd>{row.detail}</dd></div>}
    {row.call && <>
      <div><dt>输入</dt><dd>{tokenCount(row.call.input)}</dd></div>
      <div><dt>输出</dt><dd>{tokenCount(row.call.output)}</dd></div>
      <div><dt>缓存读取</dt><dd>{tokenCount(row.call.cache_read)}</dd></div>
      <div><dt>缓存写入</dt><dd>{row.call.cache_write_unknown ? "未知" : tokenCount(row.call.cache_write)}</dd></div>
      <div><dt>费用</dt><dd>{callCost(row.call)}</dd></div>
    </>}
  </dl>;
}

function Playback({ span, timeline }: { span: number; timeline: RefObject<HTMLOListElement | null> }) {
  const [position, setPosition] = useState(span);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(1);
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
  useEffect(() => {
    if (position >= span) setPlaying(false);
    timeline.current?.style.setProperty("--playhead", position < span ? position / span * 100 + "%" : "100%");
  }, [position, span, timeline]);

  function seek(ms: number) {
    setPlaying(false);
    setPosition(ms);
  }

  return <footer className="trace-playback">
    <button type="button" disabled={!span} onClick={() => {
      if (position >= span) setPosition(0);
      setPlaying(!playing);
    }}>{playing ? "暂停" : "回放"}</button>
    <button type="button" disabled={!span} aria-label="回到起点" title="回到起点" onClick={() => seek(0)}>
      <Icon name="back" size={16} />
    </button>
    <select aria-label="回放速度" value={speed} disabled={!span} onChange={event => setSpeed(Number(event.target.value))}>
      {[0.5, 1, 2, 4].map(option => <option key={option} value={option}>{option}×</option>)}
    </select>
    <input type="range" aria-label="回放位置" min="0" max={span} value={Math.round(position)} disabled={!span}
      aria-valuetext={duration(position)} onChange={event => seek(event.target.valueAsNumber)} />
    <span>{span ? duration(position) : "时间不足"}</span>
  </footer>;
}

export function TraceDialog({ run, measurement, memberLabel, context, onClose }: {
  run: AgentRun; measurement?: MeasuredRun; memberLabel?: string; context?: PanelContext; onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const selected = useRef<HTMLButtonElement>(null);
  const title = useId();
  const [query, setQuery] = useState("");
  const [opened, setOpened] = useState<string>();
  const trace = useMemo(() => runTrace(run, measurement), [run, measurement]);
  const { rows, longest, errors, span, from } = trace;
  const filter = query.trim().toLowerCase();
  const visible = rows.filter(row => [row.name, row.detail, row.source, row.state].join(" ").toLowerCase().includes(filter));
  const percent = (value: number) => span ? 100 * (value - from) / span : 0;
  const errorIndex = errors.findIndex(row => row.id === opened);
  const timeline = useRef<HTMLOListElement>(null);

  useEffect(() => {
    if (!dialog.current?.open) dialog.current?.showModal();
  }, []);
  useLayoutEffect(() => {
    if (opened) {
      selected.current?.focus({ preventScroll: true });
      selected.current?.scrollIntoView?.({ block: "center" });
    }
  }, [opened]);

  function locate(row?: Row) {
    setQuery("");
    setOpened(row?.id);
    if (row?.id === opened) selected.current?.focus();
  }

  return <dialog ref={dialog} className="trace-dialog" aria-labelledby={title} onClose={onClose} onKeyDown={event => {
    if (event.key === "Escape") event.stopPropagation();
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "f") {
      event.preventDefault();
      search.current?.focus();
      search.current?.select();
    }
  }}>
    <div className="trace-layout">
      <header className="trace-header">
        <h2 id={title}>追踪</h2>
        <label><Icon name="search" size={16} />
          <input ref={search} type="search" aria-label="搜索步骤" placeholder="搜索步骤" value={query}
            onChange={event => { setQuery(event.target.value); setOpened(undefined); }} />
        </label>
        <button type="button" className="icon-button" aria-label="关闭追踪" onClick={() => dialog.current?.close()}><Icon name="close" /></button>
      </header>
      <div className="trace-scroll">
        <dl className="trace-metrics">
          {trace.metrics.map(([key, value]) => <div key={key}><dt>{key}</dt><dd>{value}</dd></div>)}
        </dl>
        {trace.counts && <dl className="trace-billing">
          <div><dt>费用</dt><dd>{trace.counts.costs.map(cost => <span key={cost}>{cost}</span>)}</dd></div>
          <div><dt>工具失败</dt><dd>{trace.counts.failedTools}</dd></div>
          <div><dt>运行失败</dt><dd>{trace.counts.failedRuns}</dd></div>
          <div><dt>失败步骤</dt><dd>{errors.length}</dd></div>
        </dl>}
        {!!measurement?.stats.usage.aggregates && <p className="trace-note">{publicModel(measurement.model)} · 仅有整轮用量，未提供逐次调用记录。</p>}
        {!!measurement?.stats.usage.unknown_cache_writes && <p className="trace-note">未拆分的缓存写入已计入输入。</p>}
        {measurement?.usage_calls_cropped && <p className="trace-warning">逐次明细已截断，统计包含本轮全部已记录用量。</p>}
        {trace.partial && <p className="trace-warning">记录不完整，统计仅含已记录的内容。</p>}
        {context && measurement &&
          <RunMessageLinks key={context.revision} run={run} context={context} measurement={measurement} />}
        <div className="trace-toolbar">
          <strong><Avatar id={run.member_id} size={24} />{memberLabel || run.member_name || "成员不可见"}</strong>
          <button type="button" disabled={!longest} onClick={() => locate(longest)}>最慢步骤</button>
          <button type="button" disabled={!errors.length} onClick={() => locate(errors[(errorIndex + 1) % errors.length])}>
            {errors.length > 1 ? "下一处错误" : "定位错误"}
          </button>
        </div>
        <div className="trace-axis">
          <span>实际步骤 · {visible.length}</span>
          <div>{span ? ticks.map(tick => <span key={tick}>{duration(span * tick)}</span>) : "未记录时间范围"}</div>
          <span>{measurement?.usage_calls?.length ? "时长或用量" : "时长"}</span>
        </div>
        <ol ref={timeline} className="trace-rows" aria-label="实际步骤">
          {visible.map(row => {
            const expanded = opened === row.id;
            return <li key={row.id} data-kind={row.kind} data-failed={row.failed}>
              <button type="button" className="trace-row" ref={expanded ? selected : undefined}
                aria-expanded={expanded} onClick={() => setOpened(expanded ? undefined : row.id)}>
                <span className="trace-name"><Icon name={icons[row.kind]} size={16} />
                  <span>{row.name}{row.detail && " · " + row.detail}</span>
                  {row.failed ? <small>失败</small> : row.state === "结果待核对" && <small>待核对</small>}
                </span>
                <span className="trace-track" aria-hidden="true">
                  {row.at !== undefined && <i style={{ left: percent(row.at) + "%", width: (span ? (row.elapsed ?? 0) / span * 100 : 0) + "%" }} />}
                </span>
                <span className="trace-time">{rowTime(row)}{row === longest && <small>最慢</small>}</span>
              </button>
              {expanded && <StepDetail row={row} />}
            </li>;
          })}
        </ol>
        {!visible.length && <p className="trace-empty">没有匹配的步骤</p>}
        <div className="trace-legend">
          <span hidden={!rows.some(row => row.kind === "phase")}>公开阶段</span>
          <span hidden={!rows.some(row => row.kind === "tool")}>工具</span>
          <span hidden={!rows.some(row => row.kind === "file")}>文件回执</span>
          <span hidden={!rows.some(row => row.kind === "wait")}>等待</span>
          <span hidden={!rows.some(row => row.kind === "model")} className="trace-point-key">模型记录点</span>
          <span hidden={!errors.length}>失败</span>
        </div>
      </div>
      <Playback key={span} span={trace.canReplay ? span : 0} timeline={timeline} />
    </div>
  </dialog>;
}
